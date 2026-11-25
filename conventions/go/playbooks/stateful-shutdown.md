## 1. Four Distinct Shutdown Layers (Supervisor vs Stateless Gateway)
A stateless HTTP gateway only drains in-flight requests (`srv.Shutdown(10s)`). A stateful runtime supervisor (e.g. managing agent sessions, SSE streams, child processes, and persistent journals) closes **execution authority**:
1. **Orchestration Layer (Pod termination)**: Controller deletes Pod -> Kubelet sends `SIGTERM` (`tini` PID 1 forwards to Go binary).
2. **Supervisor Layer (`Server.Close`)**:
   - Trigger HTTP `Shutdown` immediately so no new connections enter;
   - Concurrently run `Host.Close`: set `closing = true` (reject new commands), cancel background loops, **close SSE/event subscriptions** (otherwise HTTP `Shutdown` blocks until timeout!), stop child processes in parallel, and collect `ExitProof.DescendantsConfirmed`;
   - Release persistent ownership record (`CleanShutdown = true` **only** if all exit proofs succeeded; `false` forces a fencing receipt on next Pod boot);
   - Wait for HTTP drain within a bounded budget (e.g. 15s < 30s Pod grace period);
   - Close the durable journal/DB **last** after the ownership record is committed.
3. **Crash Convergence Checklist**: when a child process/RPC stream dies unexpectedly, do not merely mark the session `failed` — also terminate active turns, expire pending interactions, stop surviving process groups, and release capacity slots/reservations!
