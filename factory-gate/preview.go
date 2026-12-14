package main

import (
	"regexp"
)

// Branch previews of factory-ui (staging gate only, GATE_PREVIEW_TEST_SIGNIN=on). A preview's origin
// (<project>-git-<branch>-<team>.vercel.app) shares no WebAuthn RP ID with the gate, so it can't run the passkey
// step. There, and only there, the staging test link signs factory-test in without one: the token must carry the
// project's Vercel preview environment, the origin must be a factory-ui branch alias, the session is factory-test's
// only (the test link names no one else), lasts two hours from sign-in, keeps the address it signed in from, and is
// accepted on previews alone, as no other session is. On a preview the gate serves nothing but the test sign-in, the
// nonce sign-in (testpair.go), the session check, sign-out and the Front desk forward. Production and staging.factory keep the passkey for everyone.

const (
	previewEnvironment = "preview"
	previewKind        = "preview-test"
)

func branchPreviewOrigin(settings vercelSettings) *regexp.Regexp {
	return regexp.MustCompile(`^https://` + regexp.QuoteMeta(settings.project) + `-git-[a-z0-9]+(?:-[a-z0-9]+)*-` +
		regexp.QuoteMeta(settings.team) + `\.vercel\.app$`)
}

var previewRoutes = map[string]bool{testSignInPath: true, testPairPath: true, basePath + "/session": true, basePath + "/signout": true}

// previewSessionFits keeps preview sessions to previews and every other session off them.
func (req *request) previewSessionFits() bool {
	value := req.session.value
	if value.Preview != req.preview {
		return false
	}
	if !value.Preview {
		return true
	}
	return req.cfg.previews && value.Test && value.Kind == previewKind && value.Email == req.cfg.testSignInEmail &&
		req.address != "" && value.Address == req.address
}
