//go:build linux && cgo

package frontdesk

// int fcp_launcher_state(void);
import "C"

func nativePluginLauncherState() int { return int(C.fcp_launcher_state()) }
