"""Build the test Dockerfile and exercise an isolated NATS broker on local Linux."""
import asyncio
from contextlib import ExitStack
import json
from pathlib import Path
import secrets
import time

try:
    import nats
    from nats.js import api
except ModuleNotFoundError as exc:
    if exc.name != "nats":
        raise
    nats = None  # Allow unittest discovery without the optional integration client.

from check import check, docker
from contract import COMMAND, DURABLE, STREAM, SUBJECT, ContractError, decode_message, require

HERE = Path(__file__).resolve().parent
PAYLOAD = {"email_id": 42, "sender_id": 1, "from": "noreply@example.com",
           "to": "alice@example.com", "subject": "通知", "body": "<p>测试</p>"}


class TemporaryBroker:
    """Only register cleanup for resources created by this test run."""

    def __init__(self, cleanup):
        self.cleanup = cleanup
        self.restarted = False
        prefix = "ses-mq-test-" + secrets.token_hex(6)
        self.image = prefix + ":test"
        self.network = prefix + "_ses-net"
        self.volume = prefix + "_nats_data"
        require(not docker("volume", "ls", "-q", "--filter", "name=" + self.volume),
                "拒绝复用已有测试卷")
        require(not docker("image", "ls", "-q", self.image), "测试镜像标签已被占用")
        docker("build", "--network=none", "--pull=false", "--tag", self.image, str(HERE), timeout=150)
        cleanup.callback(docker, "image", "rm", self.image)
        image = json.loads(docker("image", "inspect", self.image))[0]
        official = json.loads(docker("image", "inspect", "nats:2-alpine"))[0]
        require(image["RootFS"]["Layers"] == official["RootFS"]["Layers"],
                "镜像应完整沿用官方文件系统，不能混入测试源码或其他依赖")
        self.image_id = image["Id"]
        config = image["Config"]
        require(config["Entrypoint"] == ["docker-entrypoint.sh"], "应继承 NATS 官方入口")
        require(config["Cmd"] == COMMAND, "Dockerfile CMD 不符合 §5.1")
        require(config["Healthcheck"]["Test"] == [
            "CMD", "wget", "-q", "-O", "/dev/null", "http://127.0.0.1:8222/healthz"
        ], "Dockerfile HEALTHCHECK 不符合 §2.1")
        print(f"[OK] Dockerfile  {self.image_id[:19]}  official layers / ENTRYPOINT / CMD / HEALTHCHECK")
        docker("network", "create", "--internal", self.network)
        cleanup.callback(docker, "network", "rm", self.network)
        docker("volume", "create", self.volume)
        cleanup.callback(docker, "volume", "rm", self.volume)

    async def start(self):
        # No CMD or health check overrides. Test the built image's own defaults.
        cid = docker("create", "--network", self.network, "--network-alias", "mq",
                     "--mount", f"type=volume,src={self.volume},dst=/data", self.image)
        self.cleanup.callback(self.remove, cid)
        docker("start", cid)
        for _ in range(60):
            health = docker("inspect", "-f", "{{.State.Health.Status}}", cid)
            if health != "starting":
                break
            await asyncio.sleep(0.5)
        data = check(cid, backend=self.restarted, test_image_id=self.image_id)
        require(any(m.get("Name") == self.volume and m["Destination"] == "/data"
                    for m in data["Mounts"]), "测试卷不匹配")
        ip = data["NetworkSettings"]["Networks"][self.network]["IPAddress"]
        require(bool(ip), "需要本地 Linux Docker 网桥地址")
        nc = await nats.connect(f"nats://{ip}:4222", allow_reconnect=False, connect_timeout=4)
        return cid, nc, ip

    @staticmethod
    def remove(cid):
        if docker("ps", "-aq", "--no-trunc", "--filter", "id=" + cid) == cid:
            docker("rm", "-f", cid)

    def recreate(self, cid):
        docker("stop", cid)
        docker("rm", cid)
        self.restarted = True


async def publish(js, msg_id, payload=PAYLOAD):
    wire = json.dumps(payload, ensure_ascii=False).encode()
    decode_message(wire, msg_id)
    return await js.publish(SUBJECT, wire, headers={"Nats-Msg-Id": msg_id})


def read(msg):
    require(msg.subject == SUBJECT, "投递到了错误的主题")
    return decode_message(msg.data, (msg.headers or {}).get("Nats-Msg-Id"))


async def fault_cases(js, worker):
    # A parsing failure must stop redelivery. Never contact SMTP.
    await js.publish(SUBJECT, b"{", headers={"Nats-Msg-Id": "email-53"})
    msg, = await worker.fetch(1, timeout=5)
    try:
        read(msg)
    except ContractError:
        await msg.term()
    else:
        raise AssertionError("非法 JSON 被接受")

    await publish(js, "email-54", dict(PAYLOAD, email_id=54))
    first, = await worker.fetch(1, timeout=5)
    require(read(first)["email_id"] == 54, "错误消息未终止")
    # Simulate a worker exiting without acknowledging the first delivery.
    start = time.monotonic()
    again, = await worker.fetch(1, timeout=42)
    elapsed = time.monotonic() - start
    require(29 <= elapsed and again.metadata.num_delivered == 2
            and again.metadata.sequence.stream == first.metadata.sequence.stream
            and read(again)["email_id"] == 54, "AckWait 超时重投异常")
    await again.ack_sync()
    print(f"[OK] malformed JSON -> TERM  AckWait={elapsed:.2f}s  delivery=2  ACK")

    # Fault injection only: deny even the third delivery to verify the broker cap.
    await publish(js, "email-55", dict(PAYLOAD, email_id=55))
    for attempt in range(1, 4):
        msg, = await worker.fetch(1, timeout=5)
        require(read(msg)["email_id"] == 55 and msg.metadata.num_delivered == attempt,
                "MaxDeliver 计数错误")
        await msg.nak()
    try:
        await worker.fetch(1, timeout=2)
    except nats.errors.TimeoutError:
        # A timeout alone could also mean the consumer stopped working.
        await publish(js, "email-56", dict(PAYLOAD, email_id=56))
        next_msg, = await worker.fetch(1, timeout=5)
        require(read(next_msg)["email_id"] == 56, "超出 MaxDeliver 或未收到下一条消息")
        await next_msg.ack_sync()
        print("[OK] MaxDeliver=3  no fourth delivery after NAK  next message ACK")
    else:
        raise AssertionError("出现超出 MaxDeliver 的额外投递")


async def shared_workers(js, worker, ip):
    """Two independent NATS clients pull from the same durable consumer."""
    other = await nats.connect(f"nats://{ip}:4222", allow_reconnect=False, connect_timeout=4)
    try:
        peer = await other.jetstream().pull_subscribe_bind(stream=STREAM, consumer=DURABLE)
        expected = set(range(43, 53))
        for i in sorted(expected):
            body = dict(PAYLOAD, email_id=i, to=f"member{i}@example.com")
            await publish(js, f"email-{i}", body)
        left, right = await asyncio.gather(worker.fetch(5, timeout=5), peer.fetch(5, timeout=5))
        received = [read(m)["email_id"] for m in left + right]
        require(len(received) == 10 and set(received) == expected, "共享消费有遗漏或重复")
        for msg in left + right:
            await msg.ack_sync()
        require((await js.stream_info(STREAM)).state.messages == 0, "共享消费 ACK 不完整")
        print(f"[OK] ses-workers  clients=2  received={len(left)}+{len(right)}  unique=10  messages=0")
    finally:
        await other.close()


async def exercise(broker):
    first, nc, _ = await broker.start()
    try:
        js = nc.jetstream()
        require(not (await js.streams_info()), "空卷不应预建业务流")
        # Simulate the backend only in this disposable project.
        await js.add_stream(name=STREAM, subjects=[SUBJECT], storage=api.StorageType.FILE,
                            retention=api.RetentionPolicy.WORK_QUEUE, duplicate_window=86400)
        await js.add_consumer(STREAM, api.ConsumerConfig(
            durable_name=DURABLE, filter_subject=SUBJECT,
            ack_policy=api.AckPolicy.EXPLICIT, ack_wait=30, max_deliver=3))
        check(first, backend=True, test_image_id=broker.image_id)
        ack = await publish(js, "email-42")
        again = await publish(js, "email-42")
        require(not ack.duplicate and again.duplicate and again.seq == ack.seq, "首次去重失败")
        print(f"[OK] email-42  seq={ack.seq}  duplicate=true")
    finally:
        await nc.close()

    broker.recreate(first)
    second, nc, ip = await broker.start()
    try:
        js = nc.jetstream()
        require(first != second and (await js.stream_info(STREAM)).state.messages == 1,
                "容器重建后消息未恢复")
        require((await publish(js, "email-42")).duplicate, "重建后去重状态丢失")
        print(f"[OK] 持久化 {first[:12]} -> {second[:12]}  messages=1  duplicate=true")
        worker = await js.pull_subscribe_bind(stream=STREAM, consumer=DURABLE)
        for count, delay in enumerate([5, 15, 0], 1):
            before = time.monotonic()
            msg, = await worker.fetch(1, timeout=25)
            elapsed = time.monotonic() - before
            require(msg.metadata.num_delivered == count and read(msg) == PAYLOAD,
                    "投递次数或 JSON 消息体不匹配")
            require(msg.headers["Nats-Msg-Id"] == "email-42", "消息 ID 不匹配")
            require(elapsed >= [0, 4.5, 14.5][count - 1], "过早重投")
            print(f"[OK] NumDelivered={count}  wait={elapsed:.2f}s  " +
                  (f"NAK({delay}s)" if delay else "ACK"))
            if delay:
                await msg.nak(delay=delay)
            else:
                await msg.ack_sync()
        require((await js.stream_info(STREAM)).state.messages == 0, "ACK 后队列未清空")
        retry_id = f"email-42-retry-{time.time_ns() // 1_000_000}"
        retry = await publish(js, retry_id)
        require(not retry.duplicate and retry.seq > ack.seq, "手动重发被误去重")
        msg, = await worker.fetch(1, timeout=5)
        require(read(msg) == PAYLOAD and msg.headers["Nats-Msg-Id"] == retry_id, "手动重发的消息 ID 不匹配")
        await msg.ack_sync()
        require((await js.stream_info(STREAM)).state.messages == 0, "重发后 ACK 异常")
        print(f"[OK] {retry_id}  seq={retry.seq}  duplicate=false  ACK  messages=0")
        await shared_workers(js, worker, ip)
        await fault_cases(js, worker)
    finally:
        await nc.close()


if __name__ == "__main__":
    if nats is None:
        raise SystemExit("请安装测试依赖后重试  python -m pip install -r requirements-test.txt")
    with ExitStack() as cleanup:
        asyncio.run(exercise(TemporaryBroker(cleanup)))
    print("[PASS] Dockerfile 与 JetStream 测试完成，测试资源已清理。")
