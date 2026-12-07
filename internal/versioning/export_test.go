package versioning

// SetTestHookBeforeCommitTx installs a hook invoked in commitLocked right
// before the commit transaction starts, while the GC read-lock is held.
func SetTestHookBeforeCommitTx(fn func()) (restore func()) {
	prev := testHookBeforeCommitTx
	testHookBeforeCommitTx = fn
	return func() { testHookBeforeCommitTx = prev }
}
