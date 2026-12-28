package main

// A failed window operation is different from a timeout or a change of focus.
// The latter must never turn into a request to hide a different window.
type minimizeResult int

const (
	minimized minimizeResult = iota
	unsupported
	interrupted
	hidApp
	keptWindows
	hideRejected
)

type windowActions interface {
	sameTarget() bool
	requestMinimize() minimizeResult
	pressMinimize() minimizeResult
	onlyVisibleWindow() bool
	hideApp() bool
}

func smartMinimize(w windowActions, mode string) minimizeResult {
	for _, try := range []func() minimizeResult{w.requestMinimize, w.pressMinimize} {
		if !w.sameTarget() {
			return interrupted
		}
		if result := try(); result != unsupported {
			return result
		}
	}
	if mode == "off" {
		return unsupported
	}
	if mode != "all" && !w.onlyVisibleWindow() {
		return keptWindows
	}
	if !w.sameTarget() {
		return interrupted
	}
	if w.hideApp() {
		return hidApp
	}
	return hideRejected
}
