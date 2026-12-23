package providerinstallation_test

import (
	"context"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ByteTrue/byspace/internal/providerinstallation"
)

func TestInstallationPreservesExplicitExternalOwnership(t *testing.T) {
	launch, record := fixture(t, "pi", "1.3.0")
	launch.External = true
	var reads atomic.Int32
	service := providerinstallation.New(providerinstallation.Options{
		Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil },
		ReadRelease: func(context.Context, providerinstallation.Launch) (string, error) {
			reads.Add(1)
			return "99.0.0", nil
		},
	})
	t.Cleanup(service.Close)
	inspection, err := service.Inspect(t.Context(), "external", true)
	if err != nil || inspection.Status != "unsupported" || inspection.CanUpdate {
		t.Errorf("external inspection = %+v, %v", inspection, err)
	}
	check, err := service.Check(t.Context(), "external", true)
	if err != nil || check.Status != "unsupported" {
		t.Errorf("external check = %+v, %v", check, err)
	}
	if _, err := service.Update("external"); err == nil {
		t.Error("external update accepted")
	}
	service.Close()
	if reads.Load() != 0 {
		t.Errorf("external launch read %d releases", reads.Load())
	}
	if data, err := os.ReadFile(record); !os.IsNotExist(err) {
		t.Errorf("external launch ran local command: %q, %v", data, err)
	}
}

func TestInstallationRejectsInvalidEffectiveArgvBeforeResolution(t *testing.T) {
	for _, invalid := range []string{"empty-command", "nul-command", "empty-argument", "nul-argument"} {
		t.Run(invalid, func(t *testing.T) {
			launch, record := fixture(t, "pi", "1.3.0")
			switch invalid {
			case "empty-command":
				launch.Command = " "
			case "nul-command":
				launch.Command += "\x00"
			case "empty-argument":
				launch.Args = append(launch.Args, "")
			case "nul-argument":
				launch.Args = append(launch.Args, "\x00")
			}
			var reads atomic.Int32
			service := providerinstallation.New(providerinstallation.Options{
				Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil },
				ReadRelease: func(context.Context, providerinstallation.Launch) (string, error) {
					reads.Add(1)
					return "99.0.0", nil
				},
			})
			t.Cleanup(service.Close)
			_, inspectErr := service.Inspect(t.Context(), "invalid", true)
			_, checkErr := service.Check(t.Context(), "invalid", true)
			_, updateErr := service.Update("invalid")
			for _, err := range []error{inspectErr, checkErr, updateErr} {
				if err == nil || !strings.Contains(err.Error(), "command") {
					t.Errorf("invalid effective argv was accepted: %v", err)
				}
			}
			service.Close()
			if reads.Load() != 0 {
				t.Errorf("read %d releases", reads.Load())
			}
			if data, err := os.ReadFile(record); !os.IsNotExist(err) {
				t.Errorf("invalid argv launched helper: %q, %v", data, err)
			}
		})
	}
}
