package main

func isRuntimeRefresh(msg any) bool {
	switch msg.(type) {
	case appLoaded, appRefreshTick, appContentLoaded:
		return true
	}
	return false
}
