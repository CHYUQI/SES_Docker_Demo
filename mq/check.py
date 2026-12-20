"""Read-only checks for a running SES mq container. Python 3, Docker CLI only."""
import argparse
import json
import subprocess

from contract import COMMAND, require, verify_jetstream


def docker(*args, timeout=20):
    return subprocess.check_output(["docker", *args], stdin=subprocess.DEVNULL,
                                   text=True, timeout=timeout).strip()


def check(cid, backend=False, *, test_image_id=None):
    """Check the running container without creating a stream or touching any messages."""
    data = json.loads(docker("inspect", "--type", "container", cid))[0]
    cfg = data["Config"]
    if test_image_id is None:
        require(cfg["Image"].split("@")[0] == "nats:2-alpine", "镜像应为 nats:2-alpine")
    else:
        require(data["Image"] == test_image_id, "未使用刚构建的测试镜像")
    require(cfg["Cmd"] == COMMAND, "启动参数不匹配")
    require(data["State"].get("Health", {}).get("Status") == "healthy", "容器未达到 healthy")
    require(not data["HostConfig"]["PortBindings"] and
            not any((data["NetworkSettings"].get("Ports") or {}).values()), "检测到宿主机端口映射")
    volumes = [m["Name"] for m in data["Mounts"] if m["Type"] == "volume"
               and m["Destination"] == "/data" and m["RW"]]
    require(len(volumes) == 1 and (volumes[0] == "nats_data" or volumes[0].endswith("_nats_data")),
            "缺少 nats_data:/data 可写卷")
    networks = data["NetworkSettings"]["Networks"]
    require(any(n == "ses-net" or n.endswith("_ses-net") for n in networks), "未接入 ses-net")
    print(f'[OK] {data["Name"].lstrip("/")}  {cfg["Image"]}  healthy  {volumes[0]}:/data')

    def monitor(path):
        return json.loads(docker("exec", cid, "wget", "-qO-", "http://127.0.0.1:8222/" + path))

    require(monitor("healthz").get("status") == "ok", "GET :8222/healthz 异常")
    docker("exec", cid, "nc", "-z", "-w", "3", "mq", "4222")
    js = monitor("jsz?accounts=true&streams=true&consumers=true&config=true")
    require(js["config"]["store_dir"].startswith("/data/"), "JetStream 存储路径不在 /data 下")
    print(f'[OK] mq:4222  /healthz=ok  JetStream={js["config"]["store_dir"]}')
    if verify_jetstream(js, backend):
        print("[OK] EMAILS  emails.send  File / WorkQueue  24h")
        print("[OK] ses-workers  Explicit  AckWait=30s  MaxDeliver=3")
    else:
        print("[INFO] 尚无 EMAILS，等待 backend 初始化。")
    return data


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description="只读检查 SES mq 及后端创建的流和消费者")
    parser.add_argument("container", nargs="?", help="容器 ID 或名称，默认检查独立项目 ses-mq")
    parser.add_argument("--backend", action="store_true", help="要求 EMAILS 和 ses-workers 已就绪")
    args = parser.parse_args()
    try:
        cid = args.container
        if cid is None:
            cid = docker("ps", "-q", "--filter", "label=com.docker.compose.project=ses-mq",
                         "--filter", "label=com.docker.compose.service=mq")
        require(len(cid.splitlines()) == 1, "未找到唯一的 mq 实例，请检查项目名或指定容器 ID")
        check(cid, args.backend)
    except (OSError, KeyError, TypeError, ValueError, subprocess.SubprocessError) as err:
        raise SystemExit(f"[FAIL] {err}")
