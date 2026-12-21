package runner

import "testing"

func TestGuestPathsWindowsDrive(t *testing.T) {
	root, cwd := guestPaths(`C:\Users\runneradmin\AppData\Local\Temp\rumdl`)
	if root != `C:\` || cwd != "/C:/Users/runneradmin/AppData/Local/Temp/rumdl" {
		t.Fatalf("guestPaths() = %q, %q", root, cwd)
	}
}
