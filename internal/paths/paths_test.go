package paths

import (
	"path/filepath"
	"testing"
)

func TestHomePrefersEnvOverUserHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FORKLAB_HOME", "")

	got, err := Home()
	if err != nil || got != filepath.Join(home, ".forklab") {
		t.Fatalf("default Home() = %q, %v; want %q", got, err, filepath.Join(home, ".forklab"))
	}

	custom := filepath.Join(t.TempDir(), "custom")
	t.Setenv("FORKLAB_HOME", custom)
	got, err = Home()
	if err != nil || got != custom {
		t.Fatalf("env Home() = %q, %v; want %q", got, err, custom)
	}
}

func TestUserPathExpandsTildeAndResolvesRelativePaths(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(work)

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"tilde path", "~/labs/demo", filepath.Join(home, "labs", "demo")},
		{"relative path", "sub/file.yaml", filepath.Join(work, "sub", "file.yaml")},
		{"absolute path", filepath.Join(work, "abs"), filepath.Join(work, "abs")},
		{"bare tilde is not expanded", "~", filepath.Join(work, "~")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := UserPath(tt.input)
			if err != nil || got != tt.want {
				t.Errorf("UserPath(%q) = %q, %v; want %q", tt.input, got, err, tt.want)
			}
		})
	}
}
