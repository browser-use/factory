// Package exevms inventories an exe.dev account, monitors VM metrics, and runs maintenance.
//
// The hourly check keeps permanent VMs, VMs with unfinished work, and VMs it cannot
// read or match safely. It archives work and rereads the relevant facts before
// deleting a task VM. A VM listed for manual review stays listed until an operator
// decides. An incident hold blocks VM deletion and destructive maintenance other
// than the explicitly safe cache cleanup. The daily sweep removes only identified
// leftovers, never active work, and prunes old archives only when safe.
//
// The shared build VM has a separate worktree and database per task and is never
// itself a task VM. Its worktree sweep and load check use the configured name.
// VM metrics are checked per limit; if a read fails, it raises nothing for that
// limit and does not interfere with checks of the remaining limits.
package exevms
