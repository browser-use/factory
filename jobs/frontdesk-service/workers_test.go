package frontdesk

const watchdogFixture = `#!/bin/sh
SESSIONS="Front desk|front-desk
Frontend|frontend-ui-fix|You own frontend work. Otherwise wait.
Monitor|monitor
Browser-harness|bug-fix|You own the harness. Otherwise wait.|on-demand"

planned() { :; }
`
