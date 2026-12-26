"""Unit tests for the zero-dependency Python Vernier plugin SDK."""

from __future__ import annotations

import io
import json
import os
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

import vernier_plugin as sdk


SAMPLE_MANIFEST = {
    "manifest_version": 1,
    "id": "acme.echo",
    "name": "Acme Echo",
    "version": "0.1.0",
    "capabilities": ["demo.echo"],
    "min_protocol": 1,
    "max_protocol": 1,
}


class PluginServerTest(unittest.TestCase):
    def test_full_ndjson_round_trip(self) -> None:
        server = sdk.PluginServer(SAMPLE_MANIFEST)
        seen_init: dict[str, object] = {}
        shutdown_called = False

        @server.on_initialize
        def handle_init(ctx: dict[str, object]) -> None:
            seen_init.update(ctx)

        @server.on_health
        def handle_health() -> dict[str, object]:
            return {"status": "ok", "details": {"ready": True}}

        @server.on_shutdown
        def handle_shutdown() -> None:
            nonlocal shutdown_called
            shutdown_called = True

        @server.handle("demo/echo")
        def handle_echo(params: dict[str, object]) -> dict[str, object]:
            return {"echo": params.get("text", "")}

        @server.handle("demo/boom")
        def handle_boom(_params: dict[str, object]) -> dict[str, object]:
            raise RuntimeError("boom failure")

        frames = [
            json.dumps({"jsonrpc": "2.0", "id": 1, "method": "demo/echo", "params": {"text": "early"}}),
            json.dumps(
                {
                    "jsonrpc": "2.0",
                    "id": 2,
                    "method": "plugin/initialize",
                    "params": {
                        "protocol_version": 1,
                        "plugin_id": "acme.echo",
                        "config": {"mode": "fast"},
                        "workspace_dir": "/tmp/ws",
                    },
                }
            ),
            json.dumps({"jsonrpc": "2.0", "id": 3, "method": "plugin/health"}),
            json.dumps({"jsonrpc": "2.0", "id": 4, "method": "demo/echo", "params": {"text": "hello"}}),
            json.dumps({"jsonrpc": "2.0", "id": 5, "method": "demo/unknown"}),
            json.dumps({"jsonrpc": "2.0", "id": 6, "method": "demo/boom"}),
            "{not valid json",
            json.dumps({"jsonrpc": "2.0", "method": "plugin/cancel", "params": {"id": 4}}),
            json.dumps({"jsonrpc": "2.0", "id": 7, "method": "plugin/shutdown"}),
            json.dumps({"jsonrpc": "2.0", "id": 8, "method": "plugin/health"}),  # must not be processed after shutdown
        ]

        stdin = io.StringIO("\n".join(frames) + "\n")
        stdout = io.StringIO()
        server.serve(stdin, stdout)

        responses = [json.loads(line) for line in stdout.getvalue().splitlines() if line.strip()]
        self.assertEqual(len(responses), 8)

        # 1: pre-init rejected with -32002
        self.assertEqual(responses[0]["id"], 1)
        self.assertEqual(responses[0]["error"]["code"], sdk.ERR_NOT_INITIALIZED)

        # 2: plugin/initialize
        self.assertEqual(responses[1]["id"], 2)
        self.assertEqual(responses[1]["result"]["protocol_version"], 1)
        self.assertEqual(responses[1]["result"]["manifest"]["id"], "acme.echo")
        self.assertEqual(seen_init["config"], {"mode": "fast"})
        self.assertEqual(seen_init["workspace_dir"], "/tmp/ws")

        # 3: plugin/health
        self.assertEqual(responses[2]["id"], 3)
        self.assertEqual(responses[2]["result"], {"status": "ok", "details": {"ready": True}})

        # 4: custom method
        self.assertEqual(responses[3]["id"], 4)
        self.assertEqual(responses[3]["result"], {"echo": "hello"})

        # 5: unknown method -> -32601
        self.assertEqual(responses[4]["id"], 5)
        self.assertEqual(responses[4]["error"]["code"], sdk.ERR_METHOD_NOT_FOUND)

        # 6: handler exception -> -32603
        self.assertEqual(responses[5]["id"], 6)
        self.assertEqual(responses[5]["error"]["code"], sdk.ERR_INTERNAL)
        self.assertIn("boom failure", responses[5]["error"]["message"])

        # 7: parse error -> -32700
        self.assertIsNone(responses[6]["id"])
        self.assertEqual(responses[6]["error"]["code"], sdk.ERR_PARSE)

        # 8: plugin/shutdown -> ok: true and loop terminates
        self.assertEqual(responses[7]["id"], 7)
        self.assertEqual(responses[7]["result"], {"ok": True})
        self.assertTrue(shutdown_called)

    def test_frame_size_cap_rejection_and_recovery(self) -> None:
        server = sdk.PluginServer(SAMPLE_MANIFEST, max_frame_bytes=128)
        oversized = json.dumps({"jsonrpc": "2.0", "id": 1, "method": "plugin/health", "params": {"pad": "x" * 300}})
        valid_health = json.dumps({"jsonrpc": "2.0", "id": 2, "method": "plugin/health"})
        valid_shutdown = json.dumps({"jsonrpc": "2.0", "id": 3, "method": "plugin/shutdown"})

        stdin = io.StringIO(oversized + "\n" + valid_health + "\n" + valid_shutdown + "\n")
        stdout = io.StringIO()
        server.serve(stdin, stdout)

        responses = [json.loads(line) for line in stdout.getvalue().splitlines() if line.strip()]
        self.assertEqual(len(responses), 3)
        self.assertIsNone(responses[0]["id"])
        self.assertEqual(responses[0]["error"]["code"], sdk.ERR_PAYLOAD_TOO_LARGE)
        self.assertEqual(responses[1]["id"], 2)
        self.assertEqual(responses[1]["result"]["status"], "ok")
        self.assertEqual(responses[2]["id"], 3)
        self.assertEqual(responses[2]["result"], {"ok": True})

    def test_maybe_handle_manifest_flag(self) -> None:
        out = io.StringIO()
        exit_codes: list[int] = []

        handled = sdk.maybe_handle_manifest_flag(["plugin.py"], SAMPLE_MANIFEST, out=out, exit_fn=exit_codes.append)
        self.assertFalse(handled)
        self.assertEqual(out.getvalue(), "")
        self.assertEqual(exit_codes, [])

        handled = sdk.maybe_handle_manifest_flag(
            ["plugin.py", "--manifest"], SAMPLE_MANIFEST, out=out, exit_fn=exit_codes.append
        )
        self.assertTrue(handled)
        self.assertEqual(exit_codes, [0])
        self.assertEqual(json.loads(out.getvalue()), SAMPLE_MANIFEST)

    def test_read_secrets_fd3_via_pipe(self) -> None:
        # Unset env returns empty dict without touching fd 3.
        self.assertEqual(sdk.read_secrets_fd3(env={}), {})

        # Real pipe test using os.pipe(), verifying payload read AND immediate fd closure.
        r_fd, w_fd = os.pipe()
        payload = json.dumps({"api_key": "s3cr3t-token", "webhook_secret": "wh-42"}) + "\n"
        os.write(w_fd, payload.encode("utf-8"))
        os.close(w_fd)

        secrets = sdk.read_secrets_fd3(fd=r_fd, env={"VRN_SECRETS_FD": str(r_fd)})
        self.assertEqual(secrets, {"api_key": "s3cr3t-token", "webhook_secret": "wh-42"})

        # Verify the read fd was closed immediately by read_secrets_fd3.
        with self.assertRaises(OSError):
            os.fstat(r_fd)

    def test_reserved_method_registration_rejected(self) -> None:
        server = sdk.PluginServer(SAMPLE_MANIFEST)
        with self.assertRaises(ValueError):
            server.handle("plugin/health")


if __name__ == "__main__":
    unittest.main()
