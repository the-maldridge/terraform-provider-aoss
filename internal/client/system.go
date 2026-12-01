package client

import "strings"

// SystemSettings are switch-wide settings outside any feature. The
// running config prints only the non-default form of each, so a missing
// line means the default.
type SystemSettings struct {
	// AllowUnsupportedTransceivers is `allow-unsupported-transceiver`
	// (default off). Third-party optics stay down without it.
	AllowUnsupportedTransceivers bool
	// DHCPConfigFileUpdate is DHCP option 66/67 processing (default on;
	// printed as `no dhcp config-file-update` when off).
	DHCPConfigFileUpdate bool
	// DHCPImageFileUpdate is DHCP firmware image processing (default on;
	// printed as `no dhcp image-file-update` when off).
	DHCPImageFileUpdate bool
	// ActivateSoftwareUpdate is polling HPE Activate for firmware
	// (default on; printed as `activate software-update disable`).
	ActivateSoftwareUpdate bool
	// ActivateProvision is zero-touch provisioning through HPE Activate
	// (default on; printed as `activate provision disable`).
	ActivateProvision bool
}

// DesiredSystemSettings holds the settings to manage; nil leaves a
// setting as it is.
type DesiredSystemSettings struct {
	AllowUnsupportedTransceivers *bool
	DHCPConfigFileUpdate         *bool
	DHCPImageFileUpdate          *bool
	ActivateSoftwareUpdate       *bool
	ActivateProvision            *bool
}

// ParseRunningConfigSystemSettings reads the system settings from a
// "show running-config" output.
func ParseRunningConfigSystemSettings(output string) (SystemSettings, error) {
	s := SystemSettings{
		DHCPConfigFileUpdate:   true,
		DHCPImageFileUpdate:    true,
		ActivateSoftwareUpdate: true,
		ActivateProvision:      true,
	}
	for _, line := range rootLines(output) {
		switch line {
		case "allow-unsupported-transceiver":
			s.AllowUnsupportedTransceivers = true
		case "no dhcp config-file-update":
			s.DHCPConfigFileUpdate = false
		case "no dhcp image-file-update":
			s.DHCPImageFileUpdate = false
		case "activate software-update disable":
			s.ActivateSoftwareUpdate = false
		case "activate provision disable":
			s.ActivateProvision = false
		case "no dhcp", "activate", "activate software-update", "activate provision":
			return SystemSettings{}, halfRead(line)
		}
	}
	return s, nil
}

// BuildSystemSettingsConfig returns the lines that move current to the
// managed settings in desired, or "" when nothing changes.
//
// Unsupported transceivers are only ever allowed, never disallowed:
// disallowing drops third-party optics, which then need reseating (or
// the chassis a power cycle) to come back, so callers must refuse it.
// The `confirm` form skips the switch's warranty [y/n] prompt.
func BuildSystemSettingsConfig(current SystemSettings, desired DesiredSystemSettings) string {
	var lines []string
	toggle := func(want *bool, have bool, on, off string) {
		if want != nil && *want != have {
			if *want {
				lines = append(lines, on)
			} else {
				lines = append(lines, off)
			}
		}
	}
	if d := desired.AllowUnsupportedTransceivers; d != nil && *d && !current.AllowUnsupportedTransceivers {
		lines = append(lines, "allow-unsupported-transceiver confirm")
	}
	toggle(desired.DHCPConfigFileUpdate, current.DHCPConfigFileUpdate, "dhcp config-file-update", "no dhcp config-file-update")
	toggle(desired.DHCPImageFileUpdate, current.DHCPImageFileUpdate, "dhcp image-file-update", "no dhcp image-file-update")
	toggle(desired.ActivateSoftwareUpdate, current.ActivateSoftwareUpdate, "activate software-update enable", "activate software-update disable")
	toggle(desired.ActivateProvision, current.ActivateProvision, "activate provision enable", "activate provision disable")
	return strings.Join(lines, "\n")
}
