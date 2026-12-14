package frontdesk

import "testing"

func TestFinishRecordDeployParts(t *testing.T) {
	for text, want := range map[string]bool{
		"Deployed: production deployment":                                                                                      true,
		"Deployed: production release":                                                                                         true,
		"Deployed: dashboard frontend Vercel production deploy":                                                                true,
		"Deployed: dashboard backend production deploy and dashboard frontend Vercel production deploy":                        true,
		"Deployed: production release and dashboard backend production deploy and dashboard frontend Vercel production deploy": true,
		"Deployed: production release and dashboard frontend Vercel production deploy":                                         true,
		"Deployed: dashboard frontend Vercel production deploy and dashboard backend production deploy":                        false,
		"Deployed: production release and production release":                                                                  false,
		"Deployed: something else":                                                                                             false,
		"Deployed: dashboard backend production deploy and something else":                                                     false,
		"Deployed: dashboard frontend Vercel production deploy is broken on the phone":                                         false,
		"Deployed: dashboard backend production deploy and":                                                                    false,
	} {
		if got := FinishRecord(text); got != want {
			t.Errorf("FinishRecord(%q) = %v, want %v", text, got, want)
		}
	}
}
