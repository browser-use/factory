package frontdesk

func builtinPlugins(registrations []Registration, home, path string) builtins {
	return commandPlugins(registrations, home, path)
}
