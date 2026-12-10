# Repository guidance

This is an open-source NICo provider proof of concept. Keep it a small adapter
around NICo APIs and upstream Karpenter controllers.

- Use only publicly accessible, open-source implementation references. Verify
  source links without authentication before citing them.
- Keep credentials, cloud account and host identifiers, deployment records,
  research checkouts, and generated runtime state out of Git.
- Keep provider logic separate from demo setup. Reuse upstream scheduling,
  NodeClaim lifecycle, draining, and consolidation.
- Run `go test ./...` and `go vet ./...` for Go changes. For lifecycle changes,
  run the kind/NICo-SIM demonstration and check worker creation and deletion.
- Describe only validated behavior. NICo-SIM results do not establish physical
  NICo hardware, GPU, or NVKE integration support.
- Write runbooks as operational procedures with commands and expected results.
