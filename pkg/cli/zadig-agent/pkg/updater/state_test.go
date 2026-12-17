package updater

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/koderover/zadig/v2/pkg/cli/zadig-agent/config"
	"github.com/koderover/zadig/v2/pkg/tool/agentupgrade"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

func TestPrepareManualInstallClearsFailedUpgradeState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	origVersion := config.BuildAgentVersion
	config.BuildAgentVersion = "2.0.0"
	t.Cleanup(func() { config.BuildAgentVersion = origVersion })

	id := primitive.NewObjectID().Hex()
	binDir := filepath.Join(home, "bin")
	stageDir := filepath.Join(binDir, ".zadig-upgrade-"+id)
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "candidate"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	err := changeState(func(*state) (*state, error) {
		return &state{
			Report: agentupgrade.Report{
				ID:     id,
				Status: agentupgrade.Failed,
				Error:  "download failed",
			},
			FromVersion:      "1.0.0",
			TargetVersion:    "2.0.0",
			Executable:       filepath.Join(binDir, "zadig-agent"),
			Directory:        stageDir,
			WorkingDirectory: home,
			Arguments:        []string{"start"},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Automatic startup still blocks when version differs from failed FromVersion.
	if err := CheckStartup(); err == nil {
		t.Fatalf("expected CheckStartup to block on mismatched failed upgrade state")
	}

	// Explicit manual install clears the stale state and unblocks subsequent startup.
	if err := PrepareManualInstall(); err != nil {
		t.Fatalf("PrepareManualInstall failed: %v", err)
	}
	if err := CheckStartup(); err != nil {
		t.Fatalf("CheckStartup after PrepareManualInstall failed: %v", err)
	}
	if _, err := os.Stat(stageDir); !os.IsNotExist(err) {
		t.Fatalf("expected staging dir %q to be removed, stat err = %v", stageDir, err)
	}
}

func TestPrepareManualInstallRefusesWhileHelperActive(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	p, err := statePath()
	if err != nil {
		t.Fatal(err)
	}
	lock, err := tryLock(p + ".helper.lock")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()

	err = PrepareManualInstall()
	if err == nil || !strings.Contains(err.Error(), "agent upgrade is being applied") {
		t.Fatalf("PrepareManualInstall err = %v, want active upgrade error", err)
	}
}
