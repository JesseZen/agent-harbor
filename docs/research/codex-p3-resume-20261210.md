# P3 resume: independent worktree, 2026-12-10

Base: `4da8a03c52da1ec4faabf10c378f092a71994d0b`; branch
`dot/p3-resume-20261210`. No change to the seven previous P3 worktrees.
Retain Linux opt-in scope. Reviewed B1 and per-run callbacks stay private;
a shared server's thread list cannot prove the UUID mounted by one window.

## Admission checkpoint

A JSON hook setting that is absent, null, or not a boolean is not explicit
evidence that native hooks are off. The old admission path decoded a complete
feature map into Go booleans and discarded decode errors. A zero-valued entry
could therefore look like an explicit false. The generated regression
`TestP3PoolNeedsExplicitBooleanHooksProperty` checks nine wire shapes with
and without a configured callback. This is a protocol-boundary regression,
not an observation that official Codex emits every synthetic input.
