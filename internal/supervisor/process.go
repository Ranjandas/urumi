package supervisor

// CheckProcessAlive reports whether pid is still running and matches expectedStartTime.
func CheckProcessAlive(pid int, expectedStartTime string) (alive bool, mismatch bool, err error) {
	if pid <= 1 {
		return false, false, nil
	}
	actual, ok, err := ReadProcessStartTime(pid)
	if err != nil {
		return false, false, err
	}
	if !ok {
		return false, false, nil
	}
	if expectedStartTime == "" || actual != expectedStartTime {
		return true, true, nil
	}
	return true, false, nil
}
