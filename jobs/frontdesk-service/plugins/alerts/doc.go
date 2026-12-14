// Package alerts stores and groups alerts, verifies them, and runs monitors.
//
// Alerts close only when verified. An alert carries a check, a command answering
// "is this over?": exit 0 yes, exit 1 no, anything else it can't tell. The service
// runs it every minute and closes the alert after three passes in a row, recording
// why. Nothing expires: a check that can't run leaves the alert open, saying so.
// An alert with no machine check is reviewed by a short fresh session, which
// closes it with a written reason or leaves it open with one. A person's Close
// is the exception, recorded as not verified; a source raising the same check
// again changes nothing until that check has passed once. The same pass starts
// each new cause's investigation.
//
// A raise joins the open group for its cause within the grouping window, or
// starts a group named after its first alert. Old and test alerts without groups
// start no investigation. The rest of a group's state is worked out on read.
//
// Collectors run sequential and parallel reads on a fast timer and paced reads
// separately. A failed read keeps its last good value and records what failed.
// Terminal monitoring records interactive shells, elevated commands from a
// terminal, web terminals and recently written shell histories without leaking
// the command line. The host supplies installation-specific reads and evidence.
package alerts
