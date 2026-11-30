package provider

import (
	"context"
	"fmt"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

var hostnameRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$`)

var (
	_ resource.ResourceWithConfigure   = (*hostnameResource)(nil)
	_ resource.ResourceWithImportState = (*hostnameResource)(nil)
)

type hostnameResource struct {
	cfg *Config
}

type hostnameModel struct {
	ID       types.String `tfsdk:"id"`
	Hostname types.String `tfsdk:"hostname"`
}

// NewHostnameResource returns the aoss_hostname resource.
func NewHostnameResource() resource.Resource {
	return &hostnameResource{}
}

func (r *hostnameResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_hostname"
}

func (r *hostnameResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages the switch hostname.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "The configured hostname.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"hostname": schema.StringAttribute{
				Required:    true,
				Description: "The hostname to configure on the switch.",
				Validators: []validator.String{
					stringFunc{desc: "must be a valid hostname", check: validateHostname},
				},
			},
		},
	}
}

func (r *hostnameResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.cfg = providerConfig(req.ProviderData, &resp.Diagnostics)
}

func (r *hostnameResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func validateHostname(name string) error {
	if name == "" {
		return fmt.Errorf("must not be empty")
	}
	if len(name) > 63 {
		return fmt.Errorf("must be 63 characters or fewer (got %d)", len(name))
	}
	if !hostnameRe.MatchString(name) {
		return fmt.Errorf("%q must start and end with an alphanumeric character and contain only letters, digits, dots, underscores, and hyphens", name)
	}
	return nil
}

// readHostname fetches the hostname currently set on the switch.
func readHostname(ctx context.Context, cl *client.Client) (string, error) {
	output, err := cl.Show(ctx, "show running-config")
	if err != nil {
		return "", err
	}
	cfg, err := client.ParseRunningConfig(output)
	if err != nil {
		return "", err
	}
	return cfg.Hostname, nil
}

func (r *hostnameResource) write(ctx context.Context, m *hostnameModel) error {
	name := m.Hostname.ValueString()
	err := useSwitch(ctx, r.cfg, func(cl *client.Client) error {
		_, err := cl.SendConfig(ctx, fmt.Sprintf(`hostname %q`, name))
		return err
	})
	if err != nil {
		return err
	}
	m.ID = types.StringValue(name)
	return nil
}

func (r *hostnameResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m hostnameModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("Error setting hostname", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *hostnameResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m hostnameModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.write(ctx, &m); err != nil {
		resp.Diagnostics.AddError("Error setting hostname", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *hostnameResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var name string
	err := useSwitch(ctx, r.cfg, func(cl *client.Client) error {
		var err error
		name, err = readHostname(ctx, cl)
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Error reading hostname", err.Error())
		return
	}
	if name == "" {
		// The switch has no hostname statement; treat as absent so an
		// import or refresh of a removed resource does not error.
		resp.State.RemoveResource(ctx)
		return
	}
	m := hostnameModel{ID: types.StringValue(name), Hostname: types.StringValue(name)}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *hostnameResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
	// No device-side command: removing the resource only drops it from
	// state. The switch keeps its current hostname.
}
