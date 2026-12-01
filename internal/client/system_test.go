package client

import "testing"

func TestParseRunningConfigSystemSettings(t *testing.T) {
	core0, err := ParseRunningConfigSystemSettings(core0RunningConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	if want := (SystemSettings{AllowUnsupportedTransceivers: true}); core0 != want {
		t.Fatalf("core0 = %+v, want %+v", core0, want)
	}
	idf02, err := readIdf02RunningConfig(t)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseRunningConfigSystemSettings(idf02)
	if err != nil {
		t.Fatal(err)
	}
	defaults := SystemSettings{DHCPConfigFileUpdate: true, DHCPImageFileUpdate: true, ActivateSoftwareUpdate: true, ActivateProvision: true}
	if got != defaults {
		t.Fatalf("idf02 = %+v, want defaults %+v", got, defaults)
	}
	// Indented lines belong to blocks, not the system.
	got, err = ParseRunningConfigSystemSettings("interface 1\n   allow-unsupported-transceiver\n   exit\n")
	if err != nil || got != defaults {
		t.Fatalf("indented = %+v, %v", got, err)
	}
}

func TestBuildSystemSettingsConfig(t *testing.T) {
	yes, no := true, false
	defaults := SystemSettings{DHCPConfigFileUpdate: true, DHCPImageFileUpdate: true, ActivateSoftwareUpdate: true, ActivateProvision: true}
	core0 := SystemSettings{AllowUnsupportedTransceivers: true}
	tests := map[string]struct {
		current SystemSettings
		desired DesiredSystemSettings
		want    string
	}{
		"harden defaults": {defaults, DesiredSystemSettings{&yes, &no, &no, &no, &no},
			"allow-unsupported-transceiver confirm\nno dhcp config-file-update\nno dhcp image-file-update\nactivate software-update disable\nactivate provision disable"},
		"core0 already matches": {core0, DesiredSystemSettings{&yes, &no, &no, &no, &no}, ""},
		"re-enable":             {core0, DesiredSystemSettings{DHCPImageFileUpdate: &yes, ActivateProvision: &yes}, "dhcp image-file-update\nactivate provision enable"},
		"unmanaged":             {defaults, DesiredSystemSettings{}, ""},
		// Disallowing is the caller's to refuse; the builder never sends it.
		"never disallow transceivers": {core0, DesiredSystemSettings{AllowUnsupportedTransceivers: &no}, ""},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := BuildSystemSettingsConfig(tc.current, tc.desired); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
