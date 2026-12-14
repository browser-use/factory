//go:build linux && !cgo

package frontdesk

func nativePluginLauncherState() int { return -1 }
