"""SES-SPEC-v1.0.0-FROZEN §5. Pure validation helpers for tests and diagnostics."""
import json
import re

STREAM = "EMAILS"
SUBJECT = "emails.send"
DURABLE = "ses-workers"
COMMAND = ["-js", "-sd", "/data", "-m", "8222"]
ID_KEYS = ("email_id", "sender_id")
TEXT_KEYS = ("from", "to", "subject", "body")


class ContractError(ValueError):
    """Messages name the failing field without logging email content."""


def require(condition, message):
    if not condition:
        raise ContractError(message)


def _unique_fields(pairs):
    obj = {}
    for key, value in pairs:
        require(key not in obj, "JSON 字段重复")
        obj[key] = value
    return obj


def decode_message(payload, message_id):
    """Validate the six wire fields and the initial or manual retry Nats-Msg-Id."""
    try:
        obj = json.loads(payload.decode("utf-8"), object_pairs_hook=_unique_fields)
    except (UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise ContractError("消息必须是 UTF-8 JSON") from exc
    require(isinstance(obj, dict) and set(obj) == set(ID_KEYS + TEXT_KEYS), "消息字段不符合 §5.2")
    for key in ID_KEYS:
        # bool is a subclass of int in Python, but not a JSON int64.
        require(type(obj[key]) is int and -(2**63) <= obj[key] < 2**63, f"{key} 应为 int64")
    for key in TEXT_KEYS:
        require(isinstance(obj[key], str), f"{key} 应为字符串")
    prefix = f'email-{obj["email_id"]}'
    require(isinstance(message_id, str) and
            re.fullmatch(prefix + r"(?:-retry-[0-9]+)?", message_id), "Nats-Msg-Id 与消息不匹配")
    return obj


def _expect(config, name, **expected):
    for key, value in expected.items():
        require(config.get(key) == value, f"{name}.{key} 应为 {value}")


def verify_jetstream(js, backend=False):
    """Read NATS /jsz details. Durations on this endpoint are nanoseconds."""
    streams = [s for account in js.get("account_details") or []
               for s in account.get("stream_detail") or [] if s.get("name") == STREAM]
    if not backend and not streams:
        return False
    require(len(streams) == 1, "未找到唯一的 EMAILS")
    stream = streams[0]
    _expect(stream["config"], STREAM, subjects=[SUBJECT], storage="file", retention="workqueue",
            duplicate_window=86_400_000_000_000)
    workers = [c for c in stream.get("consumer_detail") or [] if c.get("name") == DURABLE]
    require(len(workers) == 1, "未找到共享消费者 ses-workers")
    config = workers[0]["config"]
    _expect(config, DURABLE, durable_name=DURABLE, ack_policy="explicit",
            ack_wait=30_000_000_000, max_deliver=3)
    # No filter means all subjects of the single-subject stream.
    filters = config.get("filter_subjects") or []
    single = config.get("filter_subject")
    require(not (single and filters) and (not single or single == SUBJECT)
            and (not filters or filters == [SUBJECT]), "ses-workers 消费主题应为 emails.send")
    return True
