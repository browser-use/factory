package frontdesk

import (
	"context"
	"testing"
)

const delegationTable = `# Reference

## Delegation
| Kind | Person | Slack id | Send to | Include |
|---|---|---|---|---|
| limits | Alice | UFIXTUREALICE | DM | Print queue limits |
| billing | Johannes | UFIXTUREBILLING | DM | Invoice questions |
| proxy | Carol | UFIXTURECAROL | CFIXTUREDESIGN | Sticker routing questions |
`

// homeStore opens the tasks.db the commands under home use.
func homeStore(t *testing.T, home string) *store {
	t.Helper()
	st, err := openHomeStore(append(BasePlugins(), DefaultPlugins()...), context.Background(), home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.close() })
	return st
}
