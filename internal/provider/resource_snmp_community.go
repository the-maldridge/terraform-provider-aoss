package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*snmpCommunityResource)(nil)
	_ resource.ResourceWithImportState = (*snmpCommunityResource)(nil)
)

type snmpCommunityResource struct {
	cfg *Config
}

type snmpCommunityModel struct {
	ID         types.String `tfsdk:"id"`
	Community  types.String `tfsdk:"community"`
	Access     types.String `tfsdk:"access"`
	Restricted types.Bool   `tfsdk:"restricted"`
}

// NewSNMPCommunityResource returns the aoss_snmp_community resource.
func NewSNMPCommunityResource() resource.Resource {
	return &snmpCommunityResource{}
}

// redactCommunity removes the community string from err, since switch
// errors quote the command that failed and the string acts as a password.
func redactCommunity(err error, community string) error {
	if err == nil || community == "" {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), community, "<community>"))
}

// snmpCommunityID derives a stable id that does not reveal the community
// string, which acts as a password.
func snmpCommunityID(community string) string {
	sum := sha256.Sum256([]byte(community))
	return "snmp-community-" + hex.EncodeToString(sum[:8])
}

func (r *snmpCommunityResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_snmp_community"
}

func (r *snmpCommunityResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages an SNMPv1/v2c community (`snmp-server community`). " +
			"Community strings travel in clear text on the network and are stored in Terraform state; treat both accordingly.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "A hash of the community string, so the id does not reveal it.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"community": schema.StringAttribute{
				Required:    true,
				Sensitive:   true,
				Description: "The community string: 1-32 printable characters without spaces, double quotes or backslashes. Changing it replaces the community. Import with the community string as the id.",
				Validators: []validator.String{
					stringFunc{desc: "must be a valid community string", check: client.ValidateSNMPCommunityName},
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"access": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(client.SNMPAccessOperator),
				Description: "The access level: \"operator\" (read-only, default) or \"manager\" (read-write).",
				Validators: []validator.String{
					stringvalidator.OneOf(client.SNMPAccessOperator, client.SNMPAccessManager),
				},
			},
			"restricted": schema.BoolAttribute{
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
				Description: "Whether the community is limited to the switch's own MIB view (default true). False gives an unrestricted view.",
			},
		},
	}
}

func (r *snmpCommunityResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.cfg = providerConfig(req.ProviderData, &resp.Diagnostics)
}

// ImportState takes the community string as the import id.
func (r *snmpCommunityResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if err := client.ValidateSNMPCommunityName(req.ID); err != nil {
		resp.Diagnostics.AddError("Invalid import id", "the import id must be the community string, which "+err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("community"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), snmpCommunityID(req.ID))...)
}

func readSNMPCommunity(ctx context.Context, cl *session, name string) (client.SNMPCommunity, bool, error) {
	output, err := cl.Show(ctx, "show running-config")
	if err != nil {
		return client.SNMPCommunity{}, false, err
	}
	communities, err := client.ParseRunningConfigSNMPCommunities(output)
	if err != nil {
		return client.SNMPCommunity{}, false, err
	}
	c, ok := communities[name]
	return c, ok, nil
}

// write sends the community with every setting stated and confirms the
// switch reports it as asked.
func (r *snmpCommunityResource) write(ctx context.Context, m *snmpCommunityModel) error {
	want := client.SNMPCommunity{
		Name:       m.Community.ValueString(),
		Access:     m.Access.ValueString(),
		Restricted: m.Restricted.ValueBool(),
	}
	err := useSwitch(ctx, r.cfg, func(cl *session) error {
		if err := cl.SendConfig(ctx, client.SNMPCommunityCommand(want)); err != nil {
			return err
		}
		got, ok, err := readSNMPCommunity(ctx, cl, want.Name)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("community not present after configuring it")
		}
		if got != want {
			return fmt.Errorf("community is %s/restricted=%v on the switch, want %s/restricted=%v", got.Access, got.Restricted, want.Access, want.Restricted)
		}
		return nil
	})
	if err != nil {
		return err
	}
	m.ID = types.StringValue(snmpCommunityID(want.Name))
	return nil
}

func (r *snmpCommunityResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m snmpCommunityModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("Error configuring SNMP community", redactCommunity(err, m.Community.ValueString()).Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *snmpCommunityResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m snmpCommunityModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("Error configuring SNMP community", redactCommunity(err, m.Community.ValueString()).Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *snmpCommunityResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m snmpCommunityModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var (
		c  client.SNMPCommunity
		ok bool
	)
	err := useSwitch(ctx, r.cfg, func(cl *session) error {
		var err error
		c, ok, err = readSNMPCommunity(ctx, cl, m.Community.ValueString())
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Error reading SNMP community", redactCommunity(err, m.Community.ValueString()).Error())
		return
	}
	if !ok {
		resp.State.RemoveResource(ctx)
		return
	}
	m = snmpCommunityModel{
		ID:         types.StringValue(snmpCommunityID(c.Name)),
		Community:  types.StringValue(c.Name),
		Access:     types.StringValue(c.Access),
		Restricted: types.BoolValue(c.Restricted),
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *snmpCommunityResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m snmpCommunityModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := m.Community.ValueString()
	err := useSwitch(ctx, r.cfg, func(cl *session) error {
		_, ok, err := readSNMPCommunity(ctx, cl, name)
		if err != nil || !ok {
			return err
		}
		if err := cl.SendConfig(ctx, fmt.Sprintf("no snmp-server community %q", name)); err != nil {
			return err
		}
		_, still, err := readSNMPCommunity(ctx, cl, name)
		if err != nil {
			return err
		}
		if still {
			return fmt.Errorf("community still present after delete")
		}
		return nil
	})
	if err != nil {
		resp.Diagnostics.AddError("Error removing SNMP community", redactCommunity(err, name).Error())
	}
}
