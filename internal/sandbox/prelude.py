# prelude.py: typed-обёртка target_read поверх JSONL-моста по fd 3 для run_script.
import json, os, sys

_bridge_in = os.fdopen(os.dup(3), "r", encoding="utf-8", newline="\n", buffering=1)
_bridge_out = os.fdopen(os.dup(3), "w", encoding="utf-8", newline="\n", buffering=1)
_bridge_id = 0


class TargetReadResult:
    __slots__ = ("exit_code", "stdout", "stderr", "truncated", "timed_out")

    def __init__(self, data):
        self.exit_code = int(data.get("exit_code", 1))
        self.stdout = data.get("stdout", "")
        self.stderr = data.get("stderr", "")
        self.truncated = bool(data.get("truncated", False))
        self.timed_out = bool(data.get("timed_out", False))

    def __repr__(self):
        return "TargetReadResult(exit_code=%r, truncated=%r, timed_out=%r)" % (
            self.exit_code, self.truncated, self.timed_out)


def target_read(command):
    global _bridge_id
    if not isinstance(command, str):
        raise TypeError("command must be a string")
    _bridge_id += 1
    request_id = _bridge_id
    request = {"id": request_id, "op": "target_read", "command": command}
    _bridge_out.write(json.dumps(request, ensure_ascii=False) + "\n")
    _bridge_out.flush()
    line = _bridge_in.readline()
    if not line:
        raise RuntimeError("target_read bridge closed")
    response = json.loads(line)
    if response.get("id") != request_id:
        raise RuntimeError("target_read bridge id mismatch")
    if "error" in response:
        raise RuntimeError(response["error"])
    return TargetReadResult(response)


_script_path = sys.argv[1]
sys.argv = [_script_path]
__file__ = _script_path
with open(_script_path, "r", encoding="utf-8") as _script_file:
    _script_source = _script_file.read()
exec(compile(_script_source, _script_path, "exec"))
