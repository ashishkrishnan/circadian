# Writing an adapter

An adapter is a small Go package that does one job for one kind of thing:
shut a node down, wake it, read a power group, or send a notification.
Everything specific to a product lives in its adapter and nowhere else.

## The contracts

They are in `internal/adapter/adapter.go`:

- `Shutdowner.Shutdown(ctx, req)` starts a shutdown and returns. It does
  not wait for the node to go down; the sequencer confirms that with the
  node's ready checks.
- `Waker.Wake(ctx, req)` makes one attempt to power the node on and
  returns. The sequencer waits, and tries the node's next wake method if
  the node does not become ready.
- `OutletCutter.CutOutlets(ctx, group, sense)` tells a UPS to cut and
  restore its outlets.

`req` carries the node's name and address, the adapter's options from the
model with secrets already resolved, and the model's devices. Call
`req.Notef` for anything worth knowing about a step that still succeeded.

Sense adapters implement `sense.Sensor` in `internal/sense`, and notifiers
`notify.Notifier` in `internal/notify`.

## Steps

1. Make `internal/adapters/<name>/` with a `Name` constant and an `Adapter`
   type. Document every option in the type's comment.
2. Return errors that say what to do about them. They are shown as they are.
3. Add it to `realRegistry` in `cmd/circadian/run.go`.
4. Add it to `Catalogue` in `internal/ui/catalogue.go`, so the editor
   offers it and its options. Mark secrets with `Secret: true`.
5. If a network scan can recognise the product, teach `classify` in
   `internal/discover/discover.go` to propose it.

## Tests

Test against a pretend server in the same package or a `<name>test`
package beside it: an `httptest.Server`, or the pretend SSH server in
`internal/sshx/sshtest`. The tests say what the adapter sends and how it
reads each answer, the refusals included. No test may need the real
product.

## Rules

- **Secrets** arrive resolved in `req.Options`. Never log them and never
  put them in an error; build errors from what the far side said, not from
  what was sent.
- **Nothing lab-specific** in code, tests or docs: addresses from
  192.0.2.0/24, MACs starting 02:00:00. `scripts/guard.sh` checks.
- **No retries inside the adapter.** The sequencer owns time: timeouts,
  the next wake method, the resume after a crash.
- **Idempotent.** A run that resumes may call the adapter again for a node
  that is already down or already up.
