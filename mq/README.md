# MQ · NATS JetStream

遵循 [SES-SPEC-v1.0.0-FROZEN](../SES_Architecture_and_API_Spec_v1.0.pdf) 第 2、3、5 节。服务名为 `mq`，后端通过 `NATS_URL=nats://mq:4222` 连接。监控探针为 `http://mq:8222/healthz`，持久卷为 `nats_data:/data`，端口仅在内部网络使用。

[Dockerfile](Dockerfile) 继承 `nats:2-alpine`，设置 `-js -sd /data -m 8222` 和健康检查，方便独立测试；CI 会将它发布为 `ghcr.io/chyuqi/ses-mq`。主项目部署仍按契约直接使用官方镜像。后端在启动时幂等创建和校验 `EMAILS` 流，多个副本共享 `ses-workers`。本目录不包含业务初始化脚本或部署配置。

## 离线测试

在 `mq/` 下运行，使用 Python 3.10 或以上版本，无需 Docker 和第三方包。

```bash
python3 -B -m unittest discover -v
```

[contract.py](contract.py) 校验消息的六个必填字段、int64 范围、UTF-8 JSON、首次和手动重发的 `Nats-Msg-Id`，并检查 JetStream 监控数据中的主题、持久化、去重、确认和投递配置。校验错误不会输出邮件正文。

## 联调时只读检查

将下面的 `CONTAINER_ID` 替换成实际的 mq 容器名或 ID。只读检查依赖 Python 和 Docker CLI，不写入消息。

```bash
# 后端尚未初始化时允许没有 EMAILS
python3 check.py CONTAINER_ID

# 后端启动后要求流和持久消费者均符合契约
python3 check.py --backend CONTAINER_ID
```

## 可选的独立集成测试

[test_mq.py](test_mq.py) 用于有 Docker 权限且能直连本机容器网桥的 Linux 环境。它会构建临时测试镜像，在隔离网络和空卷上模拟后端创建流与消费者。测试结束后清理临时资源。无需数据库、SMTP 或其他业务容器。

```bash
python3 -m venv ~/.venvs/ses-mq-check
~/.venvs/ses-mq-check/bin/python -m pip install -r requirements-test.txt
~/.venvs/ses-mq-check/bin/python -Bu test_mq.py
```

测试核对 24 小时去重窗口配置，重复发布同一 ID 并保卷重建，检查消息和去重状态能否恢复。它还覆盖 5 秒和 15 秒延迟重投、30 秒未确认超时、手动重发、双客户端共享消费以及解析错误时的 TERM。

投递上限测试会故意拒收第三次投递，随后确认新消息仍可消费。实际业务中，后端应依照第 5.3 节在第三次发送失败后写入失败状态并 ACK。
