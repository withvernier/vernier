"""Zero-dependency Python 3 stdlib SDK for out-of-process Vernier plugins.

Implements wire-level parity with Go's pkg/pluginapi:
- Bounded NDJSON JSON-RPC 2.0 framing over stdio
- Manifest v1 --manifest probe flag helper
- fd:3 secret injection reader (VRN_SECRETS_FD=3)
- Lifecycle enforcement: plugin/manifest, plugin/initialize, plugin/health,
  plugin/shutdown, plugin/cancel, and custom capability method dispatch
"""

from __future__ import annotations

import json
import os
import sys
from typing import Any, Callable, Mapping, Sequence

JSONRPC_VERSION = "2.0"
PROTOCOL_VERSION = 1
DEFAULT_MAX_FRAME_BYTES = 4 * 1024 * 1024
MAX_SECRETS_FD3_BYTES = 64 * 1024

METHOD_MANIFEST = "plugin/manifest"
METHOD_INITIALIZE = "plugin/initialize"
METHOD_HEALTH = "plugin/health"
METHOD_SHUTDOWN = "plugin/shutdown"
METHOD_CANCEL = "plugin/cancel"

ERR_PARSE = -32700
ERR_INVALID_REQUEST = -32600
ERR_METHOD_NOT_FOUND = -32601
ERR_INVALID_PARAMS = -32602
ERR_INTERNAL = -32603

ERR_NOT_INITIALIZED = -32002
ERR_CAPABILITY_DENIED = -32004
ERR_TIMEOUT = -32005
ERR_UNAVAILABLE = -32006
ERR_PAYLOAD_TOO_LARGE = -32007

HEALTH_OK = "ok"
HEALTH_DEGRADED = "degraded"
HEALTH_UNHEALTHY = "unhealthy"


class RPCError(Exception):
    """JSON-RPC 2.0 error returned to the Vernier plugin host."""

    def __init__(self, code: int, message: str, data: Any = None) -> None:
        super().__init__(message)
        self.code = int(code)
        self.message = str(message)
        self.data = data

    def to_dict(self) -> dict[str, Any]:
        out: dict[str, Any] = {"code": self.code, "message": self.message}
        if self.data is not None:
            out["data"] = self.data
        return out


class _FrameTooLargeError(Exception):
    """Internal sentinel raised when a single NDJSON line exceeds max_frame_bytes."""


def read_secrets_fd3(
    fd: int = 3,
    *,
    env: Mapping[str, str] | None = None,
    max_bytes: int = MAX_SECRETS_FD3_BYTES,
) -> dict[str, str]:
    """Read single-line JSON secrets from fd 3 when VRN_SECRETS_FD == "3" and close fd immediately."""
    environ = os.environ if env is None else env
    if environ.get("VRN_SECRETS_FD", "").strip() != str(fd):
        return {}
    limit = max_bytes if max_bytes > 0 else MAX_SECRETS_FD3_BYTES
    chunks: list[bytes] = []
    total = 0
    try:
        while True:
            chunk = os.read(fd, min(4096, limit + 1 - total))
            if not chunk:
                break
            total += len(chunk)
            if total > limit:
                raise ValueError(f"fd:{fd} secrets payload exceeds {limit} bytes")
            chunks.append(chunk)
    finally:
        try:
            os.close(fd)
        except OSError:
            pass
    raw = b"".join(chunks).strip()
    if not raw:
        return {}
    parsed = json.loads(raw.decode("utf-8"))
    if not isinstance(parsed, dict):
        raise ValueError("fd:3 secrets payload must be a JSON object")
    out: dict[str, str] = {}
    for k, v in parsed.items():
        if not isinstance(k, str) or not isinstance(v, str):
            raise ValueError("fd:3 secrets payload must map string keys to string values")
        out[k] = v
    return out


def maybe_handle_manifest_flag(
    argv: Sequence[str] | None,
    manifest: dict[str, Any],
    *,
    out: Any = None,
    exit_fn: Callable[[int], Any] | None = None,
) -> bool:
    """If --manifest is present in argv, print canonical JSON manifest and exit 0."""
    args = list(sys.argv if argv is None else argv)
    if "--manifest" not in args[1:] and (len(args) != 1 or args[0] != "--manifest"):
        return False
    stream = sys.stdout if out is None else out
    payload = json.dumps(manifest, indent=2, sort_keys=True, ensure_ascii=False) + "\n"
    stream.write(payload)
    stream.flush()
    if exit_fn is not None:
        exit_fn(0)
    else:
        sys.exit(0)
    return True


def _is_valid_rpc_id(value: Any) -> bool:
    if value is None or isinstance(value, str):
        return True
    if isinstance(value, bool):
        return False
    return isinstance(value, (int, float))


def _canonical_id_key(value: Any) -> str:
    if value is None:
        return ""
    return json.dumps(value, separators=(",", ":"))


def _error_response(req_id: Any, code: int, message: str, data: Any = None) -> dict[str, Any]:
    return {
        "jsonrpc": JSONRPC_VERSION,
        "id": req_id if _is_valid_rpc_id(req_id) else None,
        "error": RPCError(code, message, data).to_dict(),
    }


def _result_response(req_id: Any, result: Any) -> dict[str, Any]:
    return {
        "jsonrpc": JSONRPC_VERSION,
        "id": req_id if _is_valid_rpc_id(req_id) else None,
        "result": result,
    }


def _read_bounded_line(stream: Any, max_bytes: int) -> bytes | None:
    """Read one NDJSON line bounded by max_bytes; drain oversized lines cleanly."""
    buf = bytearray()
    oversized = False
    while True:
        chunk = stream.readline(max_bytes + 2)
        if chunk == "" or chunk == b"":
            if not buf and not oversized:
                return None
            break
        raw = chunk.encode("utf-8") if isinstance(chunk, str) else bytes(chunk)
        has_newline = raw.endswith(b"\n")
        if not oversized:
            if len(buf) + len(raw) > max_bytes + 2:
                oversized = True
                buf.clear()
            else:
                buf.extend(raw)
        if has_newline:
            break
    if oversized:
        raise _FrameTooLargeError(f"frame exceeds max size ({max_bytes} bytes)")
    line = bytes(buf).rstrip(b"\r\n")
    if len(line) > max_bytes:
        raise _FrameTooLargeError(f"frame exceeds max size ({len(line)} > {max_bytes} bytes)")
    return line


def _write_frame(stream: Any, payload: dict[str, Any], max_bytes: int) -> None:
    encoded = json.dumps(payload, separators=(",", ":"), ensure_ascii=False)
    raw = encoded.encode("utf-8")
    if len(raw) > max_bytes:
        raise _FrameTooLargeError(f"outbound frame exceeds max size ({len(raw)} > {max_bytes} bytes)")
    frame = raw + b"\n"
    try:
        stream.write(frame.decode("utf-8"))
    except TypeError:
        stream.write(frame)
    stream.flush()


class PluginServer:
    """Bounded NDJSON JSON-RPC 2.0 server for out-of-process Vernier plugins."""

    def __init__(self, manifest: dict[str, Any], max_frame_bytes: int = DEFAULT_MAX_FRAME_BYTES) -> None:
        if not isinstance(manifest, dict) or not manifest.get("id"):
            raise ValueError("manifest must be a dict with a non-empty 'id'")
        self.manifest: dict[str, Any] = dict(manifest)
        self.max_frame_bytes: int = max_frame_bytes if max_frame_bytes > 0 else DEFAULT_MAX_FRAME_BYTES
        self._handlers: dict[str, Callable[[Any], Any]] = {}
        self._on_initialize: Callable[[dict[str, Any]], Any] | None = None
        self._on_health: Callable[[], dict[str, Any]] | None = None
        self._on_shutdown: Callable[[], Any] | None = None
        self._initialized = False
        self._shutting_down = False
        self._cancelled_ids: set[str] = set()

    def handle(self, method: str) -> Callable[[Callable[[Any], Any]], Callable[[Any], Any]]:
        trimmed = method.strip() if isinstance(method, str) else ""
        if not trimmed or any(ch in trimmed for ch in "\r\n\x00"):
            raise ValueError("method name must be a non-empty string")
        if trimmed.startswith("plugin/"):
            raise ValueError(f"method {trimmed!r} is reserved for plugin lifecycle")

        def decorator(fn: Callable[[Any], Any]) -> Callable[[Any], Any]:
            self._handlers[trimmed] = fn
            return fn

        return decorator

    def on_initialize(self, fn: Callable[[dict[str, Any]], Any] | None = None) -> Any:
        def decorator(func: Callable[[dict[str, Any]], Any]) -> Callable[[dict[str, Any]], Any]:
            self._on_initialize = func
            return func

        return decorator if fn is None else decorator(fn)

    def on_health(self, fn: Callable[[], dict[str, Any]] | None = None) -> Any:
        def decorator(func: Callable[[], dict[str, Any]]) -> Callable[[], dict[str, Any]]:
            self._on_health = func
            return func

        return decorator if fn is None else decorator(fn)

    def on_shutdown(self, fn: Callable[[], Any] | None = None) -> Any:
        def decorator(func: Callable[[], Any]) -> Callable[[], Any]:
            self._on_shutdown = func
            return func

        return decorator if fn is None else decorator(fn)

    def handle_frame(self, raw_frame: str | bytes) -> tuple[dict[str, Any] | None, bool]:
        """Process a single NDJSON frame and return (response_or_none, should_stop)."""
        raw_bytes = raw_frame.encode("utf-8") if isinstance(raw_frame, str) else raw_frame
        if len(raw_bytes) > self.max_frame_bytes:
            return _error_response(None, ERR_PAYLOAD_TOO_LARGE, f"frame exceeds max size ({self.max_frame_bytes} bytes)"), False
        try:
            msg = json.loads(raw_bytes.decode("utf-8"))
        except (UnicodeDecodeError, json.JSONDecodeError) as exc:
            return _error_response(None, ERR_PARSE, f"parse json: {exc}"), False
        if not isinstance(msg, dict):
            return _error_response(None, ERR_INVALID_REQUEST, "request must be a JSON object"), False

        is_notification = "id" not in msg
        req_id = msg.get("id")
        if msg.get("jsonrpc") != JSONRPC_VERSION:
            return (None if is_notification else _error_response(req_id, ERR_INVALID_REQUEST, 'jsonrpc must be "2.0"')), False
        method = msg.get("method")
        if not isinstance(method, str) or not method.strip() or any(ch in method for ch in "\r\n\x00"):
            return (None if is_notification else _error_response(req_id, ERR_INVALID_REQUEST, "method must be a non-empty string")), False
        if not is_notification and not _is_valid_rpc_id(req_id):
            return _error_response(None, ERR_INVALID_REQUEST, "id must be a string, number, or null"), False

        return self._dispatch(method, msg.get("params"), req_id, is_notification)

    def _dispatch(
        self, method: str, params: Any, req_id: Any, is_notification: bool
    ) -> tuple[dict[str, Any] | None, bool]:
        if method == METHOD_CANCEL:
            if isinstance(params, dict) and "id" in params:
                key = _canonical_id_key(params.get("id"))
                if key:
                    self._cancelled_ids.add(key)
            return None, False

        stop = method == METHOD_SHUTDOWN
        try:
            if method == METHOD_SHUTDOWN:
                result = self._handle_shutdown()
            elif method == METHOD_MANIFEST:
                result = self.manifest
            elif method == METHOD_INITIALIZE:
                result = self._handle_initialize(params)
            elif method == METHOD_HEALTH:
                result = self._handle_health()
            else:
                result = self._invoke_custom(method, params)
        except RPCError as rpc_err:
            resp = None if is_notification else _error_response(req_id, rpc_err.code, rpc_err.message, rpc_err.data)
            return resp, stop
        except Exception as exc:  # noqa: BLE001 - plugin handler boundary
            resp = None if is_notification else _error_response(req_id, ERR_INTERNAL, str(exc))
            return resp, stop

        return (None if is_notification else _result_response(req_id, result)), stop

    def _handle_initialize(self, params: Any) -> dict[str, Any]:
        if self._initialized:
            raise RPCError(ERR_INVALID_REQUEST, "plugin already initialized")
        if params is None:
            params = {}
        if not isinstance(params, dict):
            raise RPCError(ERR_INVALID_PARAMS, "initialize params must be an object")
        if params.get("protocol_version") != PROTOCOL_VERSION:
            raise RPCError(
                ERR_INVALID_PARAMS,
                f"unsupported protocol_version {params.get('protocol_version')!r} (want {PROTOCOL_VERSION})",
            )
        plugin_id = params.get("plugin_id")
        if plugin_id and plugin_id != self.manifest.get("id"):
            raise RPCError(ERR_INVALID_PARAMS, f"plugin_id mismatch: got {plugin_id!r}, want {self.manifest.get('id')!r}")
        init_ctx = {
            "config": params.get("config") or {},
            "secrets": params.get("secrets") or {},
            "workspace_dir": params.get("workspace_dir", ""),
            "temp_dir": params.get("temp_dir", ""),
            "host_info": params.get("host_info"),
        }
        if self._on_initialize is not None:
            self._on_initialize(init_ctx)
        self._initialized = True
        return {"protocol_version": PROTOCOL_VERSION, "manifest": self.manifest}

    def _handle_health(self) -> dict[str, Any]:
        if self._on_health is None:
            return {"status": HEALTH_OK}
        res = self._on_health()
        if not isinstance(res, dict):
            return {"status": HEALTH_OK}
        out = dict(res)
        if not str(out.get("status", "")).strip():
            out["status"] = HEALTH_OK
        return out

    def _handle_shutdown(self) -> dict[str, Any]:
        already = self._shutting_down
        self._shutting_down = True
        if not already and self._on_shutdown is not None:
            self._on_shutdown()
        return {"ok": True}

    def _invoke_custom(self, method: str, params: Any) -> Any:
        if not self._initialized:
            raise RPCError(ERR_NOT_INITIALIZED, "plugin not initialized")
        handler = self._handlers.get(method)
        if handler is None:
            raise RPCError(ERR_METHOD_NOT_FOUND, f"method {method!r} not found")
        return handler({} if params is None else params)

    def serve(self, stdin: Any = None, stdout: Any = None) -> None:
        """Run the bounded NDJSON JSON-RPC 2.0 loop until EOF or plugin/shutdown."""
        in_stream = sys.stdin if stdin is None else stdin
        out_stream = sys.stdout if stdout is None else stdout
        while True:
            try:
                line = _read_bounded_line(in_stream, self.max_frame_bytes)
            except _FrameTooLargeError as exc:
                _write_frame(out_stream, _error_response(None, ERR_PAYLOAD_TOO_LARGE, str(exc)), self.max_frame_bytes)
                continue
            if line is None:
                return
            if not line.strip():
                continue
            resp, should_stop = self.handle_frame(line)
            if resp is not None:
                try:
                    _write_frame(out_stream, resp, self.max_frame_bytes)
                except _FrameTooLargeError as exc:
                    _write_frame(
                        out_stream,
                        _error_response(resp.get("id"), ERR_PAYLOAD_TOO_LARGE, str(exc)),
                        self.max_frame_bytes,
                    )
            if should_stop:
                return

    def serve_stdio(self) -> None:
        self.serve(sys.stdin, sys.stdout)
