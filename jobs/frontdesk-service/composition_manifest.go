package frontdesk

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
)

// ManifestEntry is the composer's independent contract for one registration.
type ManifestEntry struct {
	Descriptor     factory.Plugin
	Policy         ProcessPolicy
	WorkerProfiles []string
	RequireProcess bool
	RequireBind    bool
}

// Composition pairs registrations with their ordered, independently declared contract.
type Composition struct {
	Registrations []Registration
	Manifest      []ManifestEntry
}

// ValidateComposition checks a composition before dispatch without running handlers.
func ValidateComposition(c Composition) error {
	fail := func(detail string) error { return fmt.Errorf("frontdesk: invalid required composition: %s", detail) }
	if len(c.Manifest) == 0 || len(c.Registrations) != len(c.Manifest) {
		return fail("registration count")
	}
	if err := validatePluginDeclarations(c.Registrations); err != nil {
		return fail(err.Error())
	}
	for i, want := range c.Manifest {
		r := c.Registrations[i]
		if want.Descriptor.Name == "" {
			return fail("empty plugin name")
		}
		for _, command := range want.Descriptor.Commands {
			if command == "" || strings.ContainsAny(command, " \t\r\n") {
				return fail(want.Descriptor.Name + " invalid command")
			}
		}
		if !reflect.DeepEqual(r.descriptor, want.Descriptor) || r.policy != want.Policy {
			return fail(want.Descriptor.Name + " descriptor, policy or schemas")
		}
		if want.RequireProcess && (r.process == nil || r.process.Init == nil || r.process.CoreHandler == nil || r.process.Descriptor == nil) {
			return fail(want.Descriptor.Name + " process")
		}
		if (r.worker == nil) != (want.WorkerProfiles == nil) {
			return fail(want.Descriptor.Name + " worker")
		}
		if r.worker != nil && (r.worker.serve == nil || !slices.Equal(r.worker.profiles, want.WorkerProfiles)) {
			return fail(want.Descriptor.Name + " worker profiles or serve")
		}
		if (r.construct != nil) != (want.Descriptor.Version != "") || (want.RequireBind && r.bind == nil) {
			return fail(want.Descriptor.Name + " constructor")
		}
		if r.construct != nil {
			b := r.construct(&registrationContext{registrations: c.Registrations})
			if !reflect.DeepEqual(b.descriptor, want.Descriptor) || (b.command != nil) != (len(want.Descriptor.Commands) > 0) || !b.validRoutes() || (b.run != nil) != (len(want.Descriptor.Ticks) > 0) {
				return fail(want.Descriptor.Name + " binding")
			}
		}
	}
	return nil
}
