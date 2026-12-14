package main

import frontdesk "github.com/browser-use/factory/jobs/frontdesk-service"

// The public command runs the core and the open plugins; a deployment adds its own plugins with its own command.
func main() { frontdesk.MainComposition(frontdesk.OpenComposition()) }
