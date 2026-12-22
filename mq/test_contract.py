"""Offline regression tests. No NATS client or Docker engine required."""
import json
from pathlib import Path
import unittest
from unittest.mock import patch

from check import check
from contract import ContractError, decode_message, verify_jetstream


class MessageTests(unittest.TestCase):
    def setUp(self):
        self.obj = {"email_id": 42, "sender_id": 1, "from": "noreply@example.com",
                    "to": "alice@example.com", "subject": "验证码通知", "body": "<p>你好</p>"}

    def decode(self, message_id="email-42"):
        return decode_message(json.dumps(self.obj, ensure_ascii=False).encode(), message_id)

    def test_initial_and_retry(self):
        for msg_id in ("email-42", "email-42-retry-1797746279477"):
            self.assertEqual(self.decode(msg_id), self.obj)

    def test_reject_mismatching_headers(self):
        for msg_id in (None, 42, "email-43", "email-42-alias", "email-42-retry-",
                       "email-42-retry--5", "email-42-retry-1.5", "email-42\n"):
            with self.subTest(msg_id=msg_id), self.assertRaises(ContractError):
                self.decode(msg_id)

    def test_each_field_required(self):
        for key in tuple(self.obj):
            saved = self.obj.pop(key)
            with self.subTest(key=key), self.assertRaises(ContractError):
                self.decode()
            self.obj[key] = saved

    def test_reject_extra_keys(self):
        self.obj["extra"] = "oops"
        with self.assertRaises(ContractError):
            self.decode()

    def test_int64_boundaries(self):
        for value in (-(2**63), 2**63 - 1):
            self.obj.update(email_id=value, sender_id=value)
            self.assertEqual(self.decode(f"email-{value}"), self.obj)

    def test_reject_non_integer_or_overflow(self):
        for key in ("email_id", "sender_id"):
            for value in (True, None, "42", 42.0, 2**63, -(2**63) - 1):
                self.obj[key] = value
                with self.subTest(key=key, value=value), self.assertRaisesRegex(ContractError, key):
                    self.decode()
            self.obj[key] = 42

    def test_text_types(self):
        for key in ("from", "to", "subject", "body"):
            original, self.obj[key] = self.obj[key], None
            with self.subTest(key=key), self.assertRaisesRegex(ContractError, key):
                self.decode()
            self.obj[key] = original

    def test_invalid_json_or_utf8(self):
        for invalid in (b"\xff", b"{", b"null", b"[]", b"false"):
            with self.subTest(invalid=invalid), self.assertRaises(ContractError):
                decode_message(invalid, "email-42")

    def test_duplicate_key(self):
        wire = b'{"email_id":1,' + json.dumps(self.obj).encode()[1:]
        with self.assertRaisesRegex(ContractError, "重复"):
            decode_message(wire, "email-42")


class JetStreamTests(unittest.TestCase):
    def setUp(self):
        self.consumer = dict(durable_name="ses-workers", ack_policy="explicit",
                             ack_wait=30_000_000_000, max_deliver=3)
        self.stream = dict(subjects=["emails.send"], storage="file", retention="workqueue",
                           duplicate_window=86_400_000_000_000)
        self.detail = dict(name="EMAILS", config=self.stream, consumer_detail=[
            dict(name="ses-workers", config=self.consumer)])
        self.js = dict(account_details=[dict(stream_detail=[self.detail])])

    def test_before_backend(self):
        self.assertFalse(verify_jetstream({"account_details": [{}]}))
        with self.assertRaises(ContractError):
            verify_jetstream({}, backend=True)

    def test_missing_or_renamed_consumer(self):
        self.detail["consumer_detail"][0]["name"] = "wrong-worker"
        with self.assertRaisesRegex(ContractError, "ses-workers"):
            verify_jetstream(self.js, backend=True)

    def test_supported_subject_filters(self):
        for update in ({}, {"filter_subject": "emails.send"}, {"filter_subjects": ["emails.send"]}):
            self.detail["consumer_detail"][0]["config"] = dict(self.consumer, **update)
            self.assertTrue(verify_jetstream(self.js, backend=True))

    def test_incorrect_consumer_filter_regression(self):
        for update in ({"filter_subject": "emails.wrong"},
                       {"filter_subjects": ["emails.wrong"]},
                       {"filter_subjects": ["emails.send", "emails.wrong"]}):
            self.detail["consumer_detail"][0]["config"] = dict(self.consumer, **update)
            with self.subTest(update=update), self.assertRaisesRegex(ContractError, "emails.send"):
                verify_jetstream(self.js, backend=True)

    def test_frozen_stream_parameters(self):
        for key, bad in (("subjects", ["emails.other"]), ("storage", "memory"),
                         ("retention", "limits"), ("duplicate_window", 86400)):
            self.detail["config"] = dict(self.stream, **{key: bad})
            with self.subTest(key=key), self.assertRaisesRegex(ContractError, key):
                verify_jetstream(self.js, backend=True)

    def test_frozen_worker_parameters(self):
        for key, bad in (("durable_name", "renamed"), ("max_deliver", 4),
                         ("ack_policy", "none"), ("ack_wait", 30)):
            self.detail["consumer_detail"][0]["config"] = dict(self.consumer, **{key: bad})
            with self.subTest(key=key), self.assertRaisesRegex(ContractError, key):
                verify_jetstream(self.js, backend=True)


class DockerTests(unittest.TestCase):
    def test_frozen_base_image(self):
        source = Path(__file__).with_name("Dockerfile").read_text(encoding="utf-8")
        stages = [line.strip() for line in source.splitlines()
                  if line.lstrip().upper().startswith("FROM ")]
        self.assertEqual(stages, ["FROM nats:2-alpine"])

    @patch("check.docker")
    def test_official_image_check_remains_strict(self, docker):
        docker.return_value = json.dumps([{"Config": {"Image": "custom:test"}}])
        with self.assertRaisesRegex(ContractError, "nats:2-alpine"):
            check("mq")

    @patch("check.docker")
    def test_wrong_build_id_rejected(self, docker):
        docker.return_value = json.dumps([{"Config": {}, "Image": "sha256:other"}])
        with self.assertRaisesRegex(ContractError, "测试镜像"):
            check("test", test_image_id="sha256:expected")


if __name__ == "__main__":
    unittest.main()
