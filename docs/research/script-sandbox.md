# Isolated scripting for the model inside the agent container

Constraints assumed: non-root, `cap_drop: ALL`, default Docker seccomp, no userns/unshare/bwrap, no docker socket,
`read_only` rootfs + one writable volume, host bridged over a pipe. Everything marked **[verified]** was run in
Docker Engine 29 / kernel 6.8 with `--cap-drop ALL --user 65534 --security-opt no-new-privileges` and default seccomp.

## Verdict first

`python3 -I -S -B` as a subprocess of a ~40-line launcher that (a) applies Landlock via `go-landlock` v0.11.2,
(b) sets rlimits, (c) `execve`s the interpreter, plus parent-side env scrub, cwd jail, wall-clock kill and a JSONL
bridge on **fd 3**. No new runtime, one new Go dependency, ~200 lines total. Deno is the fallback if we insist on JS.

## 1. Python

What actually protects what **[verified]**:

| threat | what stops it |
|---|---|
| reads outside workspace | Landlock path allowlist — nothing else. `-I -S` is not a sandbox |
| `socket` | Landlock `RestrictNet` (ABI 4 = TCP only, kernel ≥ 6.7) + no destination is reachable |
| `os.system` / `subprocess` | only Landlock **execute** allowlist: grant execute to the interpreter binary, not `/bin` |
| env secrets | parent sets `cmd.Env` explicitly. `python3 -I` does **not** scrub `os.environ` |

Measured, with `RODirs(/usr/local/lib, /usr/local/bin)` + `ROFiles(interpreter)` + `RWDirs(/workspace)`:
`/etc/passwd`, `/proc/self/environ`, `/root/.ssh/id_rsa` → `PermissionError`; `subprocess.run(["/bin/sh",…])` →
`PermissionError`; nested `python3 -c` → OK; TCP connect → `PermissionError`; `DEEPSEEK_API_KEY` **visible in
`os.environ`** because I passed it in — the scrub must be explicit.

Landlock notes:

- Docker's default seccomp **allows** the landlock syscalls **[verified]** — no `seccomp=unconfined`, no extra caps.
  It needs `no_new_privs`, which go-landlock sets for you.
- ABI by kernel: 1→5.13, 4→6.7 (TCP), 6→6.12 (signals, abstract unix sockets), 10→UDP. Our runner kernel 6.8 has
  ABI 4: **TCP restricted, UDP not**. `RestrictScoped` is silently skipped. So UDP egress remains possible on
  Docker Desktop; the container cannot be `network_mode: none` because the agent needs DeepSeek.
- `BestEffort()` succeeds even when Landlock is unavailable — fail-closed or log the ABI: use
  `landlock.V4.Restrict(...)` (errors if unsupported) and `landlock.V11.BestEffort()` only as an upgrade.
- `Restrict` applies to the calling *thread* and is inherited across `exec`/`fork`. In Go 1.27 there is **no**
  `SysProcAttr.UseLandlock` (it is on Go master/1.28 only **[verified]**) — so the launcher is a re-exec of our own
  binary: `--child` → `Restrict(...)` → `syscall.Exec(interpreter, …)`. `NewRulesetFD` + fd passing is the
  alternative but still needs a child that calls `landlock_restrict_self`.
- Gotchas: a rule on a missing path is a hard error (`IgnoreIfMissing()` **[verified]**); the dynamic loader must be
  allowlisted (`/lib/ld-musl-aarch64.so.1` for `python:3.13-alpine` **[verified]**), as must `/dev/null`,
  `/dev/urandom`, `/dev/zero`; Landlock is path-based, so the mount path and the rule string must be identical in
  parent and child (`/workspace`).
- Landlock does not stop `fork`/`exec`; it confines descendants. Leaked daemons stay confined and die with the container.

Rejected: `RestrictedPython` (its README: "not a sandbox system or a secured environment"), Pyodide/WASM (multi-MB,
slow start, still needs a bridge), `-X` flags (not security knobs), nsjail/firejail/bubblewrap (userns, dead here),
hand-rolled seccomp BPF in the launcher (cgo-libseccomp or raw BPF for marginal gain over the container profile).

## 2. JavaScript

- **Deno 2.x** — real capability sandbox: `deno run --no-prompt --deny-run --deny-net --deny-env
  --allow-read=/workspace --allow-write=/workspace script.mjs`. `--deny-*` exist and override `--allow-*`; docs state
  `--allow-run` and `--allow-ffi` are equivalent to `--allow-all`, that the sandbox is enforced by the runtime (not the
  OS), and recommend OS sandboxing on top. Cost: `denoland/deno:bin` 44 MB compressed, `:distroless` 55 MB.
- **Node 24** — `--permission` is no longer experimental (stable since 22.13/23.5 **[docs]**). **[verified]** on
  node:24.24: fs read outside grant, fs write, `child_process`, `worker_threads` → `ERR_ACCESS_DENIED`; net blocked;
  `process.env` still readable (scrub it). But the same docs call it a seat belt, not a boundary: existing-fd fs
  calls bypass it, symlinks are followed out of the allowlist, `process._debugProcess()` is ungated. `node:24-alpine`
  is 239 MB locally.
- **Bun**: no permission model to my knowledge (not verified).
- **Pure Go**: `goja` (ES5.1 full, ES6 partial, pure Go, no OS access because there is no stdlib) or `starlark-go`
  (Python-ish, deterministic, no I/O at all) — the smallest honest "compute" sandbox, but the model then writes a
  dialect, not Python. `wazero` + a QuickJS-WASI build works too, at the cost of shipping a `.wasm` and losing stdlib.

## 3. Bridge

**fd 3 JSONL** (`cmd.ExtraFiles`) over a unix socket in the workspace: a pathname socket created by the parent lies
*outside* the child's Landlock domain, so on ABI ≥ 9 connecting to it needs `WithResolveUnix` on that directory, and
the script can unlink/forge the path. stdin/stdout JSONL collides with the script's own prints. fd 3 keeps
stdout/stderr free for capture and survives ABI 4.

The script *can* write arbitrary JSON lines on fd 3 — that is the API, not a bypass: the parent (which owns the SSH
key) validates every request against the same allowlist as the rest of the tool layer, caps size/rate, attributes it
to the current run, closes the fd and kills the process group at the end. A typed prelude (`target_read(...)`) is
just sugar over that.

Secrets: never in the child's env; key path not in the image; no `ssh`/`curl` binaries in a slim image; Landlock denies
`/proc` and `/etc`, so `/proc/<agent-pid>/environ` is unreadable **[verified: `/proc/self/environ` denied]**.
Separate uid: **not possible** from a non-root parent (setresuid needs CAP_SETUID, userns is unavailable). The only
real second-uid option is a second compose service (`network_mode: none`, `user: 1001`, no env) running a small Go
runner, reached over the shared volume — more parts than the task deserves. I found no Go reference project for the
"code interpreter + tool bridge" pattern; the closest real implementations are Anthropic's `sandbox-runtime`
(bwrap/seatbelt) and Monty's `external_lookup` host callbacks.

## 4. Ready-made

- **monty** (`pydantic/monty`, MIT, Rust, 9.3k★): Python 3.15 *subset* sandbox with no fs/env/net, host functions
  via `external_lookup`, built-in resource limits, <1 ms start. Go binding `gomonty` is experimental (purego +
  bundled shared libs, musl build tag). Runs in plain Docker; the model must accept the subset (`re`, `json`, `csv`,
  `collections`, `statistics`, `datetime`; no `enum`, `struct`, `logging`, `uuid`, no third-party packages).
- **microsandbox** (9.5k★): microVM, Linux requires KVM → dead in a container.
- **anthropics/sandbox-runtime** (7.5k★): Linux backend is bubblewrap → needs unprivileged userns → dead here.
- **Pyodide/WASM**: runs in plain Docker, but multi-MB payload, slow boot, no shell, still needs the bridge.
- **e2b / modal**: cloud, excluded. **pyscript**: browser only. **jupyter kernel gateway**: no boundary at all.

## 5. Runtime limits (non-root parent, no cgroups)

Enforceable: `RLIMIT_CPU` (per process, child can catch SIGXCPU — only the parent's wall clock is hard),
`RLIMIT_AS` (fine for python at 256–512 MB), `RLIMIT_FSIZE`, `RLIMIT_NOFILE`, `RLIMIT_CORE=0`, `RLIMIT_NPROC`
(per-uid and counts the Go parent's threads — use ~64 as a fork-bomb cap), wall clock via context + `Setpgid` +
`kill(-pgid)` (a child can `setsid` and survive — it stays Landlock-confined), output caps by reading the pipes
bounded. Not enforceable without cgroups: aggregate memory/CPU across descendants — that backstop is `mem_limit`
/ `cpus` on the agent service in compose, and the script shares it with the harness.

## 6. Minimum that is still honest

`launcher(re-exec) + Landlock(V4 fail-closed, BestEffort upgrade) + python3 -I -S -B + env scrub + cwd=/workspace +
rlimits + wall clock + output cap + fd3 bridge + typed prelude`. Residual risks the README must state:

1. `BestEffort` degrades to no Landlock on kernels < 5.13 — detect and refuse instead.
2. UDP egress is not restricted below ABI 10 (all current laptops); accept or document.
3. No per-run cgroup: a hog can OOM the agent container (shared compose limit).
4. Same uid as the harness; isolation is Landlock-only — the agent's own state/volume must stay outside the child's
   allowlist.
5. A `setsid`-detached grandchild outlives the run until the container exits (still confined, still read-only).
