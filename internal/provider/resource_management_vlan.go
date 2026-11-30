package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

// NewManagementVLANResource returns the aoss_management_vlan resource.
func NewManagementVLANResource() resource.Resource {
	return &singletonVLANResource{
		typeSuffix: "management_vlan",
		keyword:    "management-vlan",
		label:      "management",
		field:      func(c client.RunningConfig) string { return c.ManagementVLAN },
	}
}
