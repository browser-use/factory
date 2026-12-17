package frontdesk

import "github.com/browser-use/factory/jobs/frontdesk-service/factory"

// OpenPolicyPlugins returns the open policy-only registrations.
func OpenPolicyPlugins() []Registration {
	var registrations []Registration
	for _, id := range []string{"plugins/crosstalk", "plugins/github"} {
		r, _ := registrationMetadata(id)
		registrations = append(registrations, r)
	}
	return registrations
}

// OpenManifest returns a fresh contract for the open composition.
func OpenManifest() []ManifestEntry {
	unsupported := ProcessPolicy{Refusal: "process mode is unsupported"}
	return []ManifestEntry{
		{Descriptor: factory.Plugin{Name: "plugins/slack", Version: "1", Commands: []string{"slack", "slack-post", "slack-delete"}}, Policy: ProcessPolicy{ParseProcess: true}, WorkerProfiles: []string{slackCLI, slackDaemon}},
		{Descriptor: factory.Plugin{Name: "plugins/usage", Version: "1", Commands: []string{"tokens"}}, Policy: unsupported},
		{Descriptor: factory.Plugin{Name: "plugins/exevms", Version: "1", Commands: []string{"disk-clean", "job-tmp", "vm-archive", "vm-facts"}}, Policy: unsupported},
		{Descriptor: factory.Plugin{Name: "plugins/alerts", Version: "1", Commands: []string{"alert", "alert-check", "alert-brief"}}, Policy: unsupported},
		{Descriptor: factory.Plugin{Name: "plugins/release", Version: "1", Commands: []string{"release", "config"}}, Policy: unsupported},
		{Descriptor: factory.Plugin{Name: "plugins/crosstalk"}, Policy: unsupported},
		{Descriptor: factory.Plugin{Name: "plugins/github"}, Policy: unsupported},
	}
}

// OpenComposition returns the open registrations and their independent contract.
func OpenComposition() Composition {
	return Composition{Registrations: append(BasePlugins(), OpenPolicyPlugins()...), Manifest: OpenManifest()}
}
