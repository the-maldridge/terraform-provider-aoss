package provider

import (
	"context"
	"fmt"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

// singletonVLANResource manages a switch-global "<keyword> <vlan-id>"
// statement such as management-vlan or primary-vlan. The resource id is
// the VLAN id, so it changes whenever vlan_id is updated.
type singletonVLANResource struct {
	cfg *Config
	// typeSuffix is appended to the provider type name ("management_vlan").
	typeSuffix string
	// keyword is the configuration command ("management-vlan").
	keyword string
	// label names the statement in descriptions ("management").
	label string
	// field extracts the statement's VLAN id from the parsed running
	// config; "" means the statement is absent.
	field func(client.RunningConfig) string
}

var (
	_ resource.ResourceWithConfigure   = (*singletonVLANResource)(nil)
	_ resource.ResourceWithImportState = (*singletonVLANResource)(nil)
)

type singletonVLANModel struct {
	ID     types.String `tfsdk:"id"`
	VLANID types.Int64  `tfsdk:"vlan_id"`
}

// vlanIDValidator bounds a VLAN identifier to the 802.1Q range.
func vlanIDValidator() validator.Int64 {
	return int64validator.Between(1, 4094)
}

func (r *singletonVLANResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + r.typeSuffix
}

func (r *singletonVLANResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: fmt.Sprintf("Manages the %s VLAN.", r.label),
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: fmt.Sprintf("The %s VLAN identifier, as a string.", r.label),
			},
			"vlan_id": schema.Int64Attribute{
				Required:    true,
				Description: fmt.Sprintf("The %s VLAN identifier.", r.label),
				Validators:  []validator.Int64{vlanIDValidator()},
			},
		},
	}
}

func (r *singletonVLANResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.cfg = providerConfig(req.ProviderData, &resp.Diagnostics)
}

func (r *singletonVLANResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// read fetches the VLAN id currently set by the statement. A return value
// of 0 means the switch has no such statement.
func (r *singletonVLANResource) read(ctx context.Context, cl *client.Client) (int, error) {
	output, err := cl.Show(ctx, "show running-config")
	if err != nil {
		return 0, err
	}
	cfg, err := client.ParseRunningConfig(output)
	if err != nil {
		return 0, err
	}
	v := r.field(cfg)
	if v == "" {
		return 0, nil
	}
	return strconv.Atoi(v)
}

func (r *singletonVLANResource) write(ctx context.Context, m *singletonVLANModel) error {
	id := m.VLANID.ValueInt64()
	err := useSwitch(ctx, r.cfg, func(cl *client.Client) error {
		_, err := cl.SendConfig(ctx, fmt.Sprintf("%s %d", r.keyword, id))
		return err
	})
	if err != nil {
		return err
	}
	m.ID = types.StringValue(strconv.FormatInt(id, 10))
	return nil
}

func (r *singletonVLANResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m singletonVLANModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("Error setting "+r.keyword, err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *singletonVLANResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m singletonVLANModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("Error setting "+r.keyword, err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *singletonVLANResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var id int
	err := useSwitch(ctx, r.cfg, func(cl *client.Client) error {
		var err error
		id, err = r.read(ctx, cl)
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Error reading "+r.keyword, err.Error())
		return
	}
	if id == 0 {
		// The switch has no such statement; treat as absent so an import
		// or refresh of a removed resource does not error.
		resp.State.RemoveResource(ctx)
		return
	}
	m := singletonVLANModel{
		ID:     types.StringValue(strconv.Itoa(id)),
		VLANID: types.Int64Value(int64(id)),
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *singletonVLANResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m singletonVLANModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id, err := strconv.Atoi(m.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid resource id",
			fmt.Sprintf("resource id %q is not a VLAN id: %s", m.ID.ValueString(), err))
		return
	}
	err = useSwitch(ctx, r.cfg, func(cl *client.Client) error {
		current, err := r.read(ctx, cl)
		if err != nil {
			return err
		}
		if current != id {
			// The statement is already gone from the running config; the
			// delete is idempotent.
			return nil
		}
		if _, err := cl.SendConfig(ctx, fmt.Sprintf("no %s %d", r.keyword, id)); err != nil {
			return err
		}
		// Verify the statement is actually gone before reporting success.
		after, err := r.read(ctx, cl)
		if err != nil {
			return err
		}
		if after != 0 {
			return fmt.Errorf("%s %d still present after delete", r.keyword, after)
		}
		return nil
	})
	if err != nil {
		resp.Diagnostics.AddError("Error removing "+r.keyword, err.Error())
	}
}
