# Two-Phase Server Assembly & Four-Layer Stateful Shutdown Playbook

## 1. Why Split Server Assembly into Two Phases?
The boundary is **not** "pure function vs I/O" — it is **"owns no closable external resource vs requires rollback on failure"** (derived from `kube-apiserver` `CompletedOptions`, Prometheus `LoadFile`, `etcd` `StartEtcd`, and Google Wire):

| Criterion | Phase 1: Resource-Free (`resolveInputs`) | Phase 2: Resource-Owning (`newServer`) |
| --- | --- | --- |
| Owns closable external resource? | No | Yes (Bolt/DB locks, listeners, child processes, pools) |
| Needs rollback on error? | No — return `error` directly | Yes — unwind acquired resources in reverse (LIFO) order |
| Allowed operations | Validate `Config`, read files, strict YAML decode, compute digests, validate adapter `kind` | Open journal/DB, construct workspace/adapters/host, bind listeners |

### Canonical Phase 2 LIFO Unwind Guard
```go
func newServer(inputs assemblyInputs) (_ *Server, err error) {
	var cleanups []func()
	defer func() {
		if err == nil {
			return // Atomic ownership transfer to *Server!
		}
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}()

	journal, err := openJournal(inputs.journalPath)
	if err != nil {
		return nil, err
	}
	cleanups = append(cleanups, func() { _ = journal.Close() })
	// Acquire next dependency; if it fails, journal.Close() runs automatically without masking err!
	...
}
```

## 2. Stateless Gateway vs Stateful Supervisor Shutdown
Do **not** copy stateless `http.Server.Shutdown(10s)` onto a stateful supervisor that manages SSE streams, child processes, and persistent ownership leases:
1. **Initiate HTTP `Shutdown`** (stops accepting new connections immediately);
2. **Close `Host` / Supervisor FIRST** while HTTP drains in parallel:
   - Reject new commands (`closing = true`);
   - Cancel internal observation/dispatch loops;
   - Close active SSE/stream subscriptions (otherwise `http.Server.Shutdown` hangs until deadline!);
   - Stop child processes/sessions in parallel and collect `ExitProof` (`DescendantsConfirmed`);
   - Persist `CleanShutdown` (`true` only if all exit proofs succeeded; `false` requires a fencing receipt on next boot);
3. **Wait for HTTP drain completion** within bounded shutdown context (e.g. 15s < 30s Pod `terminationGracePeriodSeconds`);
4. **Close durable journal/DB LAST** after final ownership state is flushed to disk.
