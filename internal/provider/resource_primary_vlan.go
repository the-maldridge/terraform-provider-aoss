package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

// NewPrimaryVLANResource returns the aoss_primary_vlan resource.
func NewPrimaryVLANResource() resource.Resource {
	return &singletonVLANResource{
		typeSuffix: "primary_vlan",
		keyword:    "primary-vlan",
		label:      "primary",
		field:      func(c client.RunningConfig) string { return c.PrimaryVLAN },
	}
}
