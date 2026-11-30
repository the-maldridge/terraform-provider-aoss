package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/the-maldridge/terraform-provider-aoss/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*commandAuthResource)(nil)
	_ resource.ResourceWithImportState = (*commandAuthResource)(nil)
)

// commandAuthID is the fixed id of the singleton resource.
const commandAuthID = "command-authorization"

type commandAuthResource struct {
	cfg *Config
}

type commandAuthModel struct {
	ID     types.String `tfsdk:"id"`
	Method types.String `tfsdk:"method"`
}

// NewCommandAuthorizationResource returns the aoss_command_authorization
// resource.
func NewCommandAuthorizationResource() resource.Resource {
	return &commandAuthResource{}
}

func (r *commandAuthResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_command_authorization"
}

func (r *commandAuthResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Enforces local command authorization (`aaa authorization commands local`), so local users are limited to the rules of their `aoss_authorization_group`. " +
			"Declare it once per switch. It takes effect immediately, including in sessions already open. " +
			"To avoid locking itself out, the provider refuses to enable it while its own login user is a local user. " +
			"Destroying the resource turns enforcement off.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Always \"" + commandAuthID + "\".",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"method": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(client.CommandAuthLocal),
				Description: "\"local\" (default) to enforce local authorization groups, or \"none\" to turn enforcement off. RADIUS and TACACS+ methods are not supported.",
				Validators: []validator.String{
					stringvalidator.OneOf(client.CommandAuthLocal, client.CommandAuthNone),
				},
			},
		},
	}
}

func (r *commandAuthResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.cfg = providerConfig(req.ProviderData, &resp.Diagnostics)
}

func (r *commandAuthResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), commandAuthID)...)
}

// setMethod moves the switch to method and confirms it by reading it
// back, which also runs under the new enforcement.
func (r *commandAuthResource) setMethod(ctx context.Context, method string) error {
	return useSwitch(ctx, r.cfg, func(cl *session) error {
		output, err := cl.Show(ctx, "show running-config")
		if err != nil {
			return err
		}
		current, err := client.ParseRunningConfigCommandAuthorization(output)
		if err != nil {
			return err
		}
		if current == method {
			return nil
		}
		if method != client.CommandAuthNone {
			// Enforcement applies at once, to this session too. A
			// local user's group may not permit the commands the
			// provider runs, which would cut it off mid-apply.
			groups, err := client.ParseRunningConfigAuthGroups(output)
			if err != nil {
				return err
			}
			if group, ok := client.LocalUserGroup(groups, r.cfg.Username); ok {
				return fmt.Errorf("refusing to enable command authorization: the provider logs in as %q, a local user in group %q, and could lock itself out; use an account that is not a local user (such as manager)", r.cfg.Username, group)
			}
		}
		if err := cl.SendConfig(ctx, client.CommandAuthorizationCommand(method)); err != nil {
			return err
		}
		output, err = cl.Show(ctx, "show running-config")
		if err != nil {
			return err
		}
		after, err := client.ParseRunningConfigCommandAuthorization(output)
		if err != nil {
			return err
		}
		if after != method {
			return fmt.Errorf("command authorization is %q on the switch after the change, want %q", after, method)
		}
		return nil
	})
}

func (r *commandAuthResource) write(ctx context.Context, plan tfsdkGetter, state tfsdkSetter, diags *diag.Diagnostics) {
	var m commandAuthModel
	diags.Append(plan.Get(ctx, &m)...)
	if diags.HasError() {
		return
	}
	if err := r.setMethod(ctx, m.Method.ValueString()); err != nil {
		diags.AddError("Error configuring command authorization", err.Error())
		return
	}
	m.ID = types.StringValue(commandAuthID)
	diags.Append(state.Set(ctx, &m)...)
}

func (r *commandAuthResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.write(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *commandAuthResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.write(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *commandAuthResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var method string
	err := useSwitch(ctx, r.cfg, func(cl *session) error {
		output, err := cl.Show(ctx, "show running-config")
		if err != nil {
			return err
		}
		method, err = client.ParseRunningConfigCommandAuthorization(output)
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Error reading command authorization", err.Error())
		return
	}
	// A method set by hand outside local/none (radius, tacacs, auto) is
	// recorded as is, so the plan shows it changing back.
	m := commandAuthModel{ID: types.StringValue(commandAuthID), Method: types.StringValue(method)}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *commandAuthResource) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	if err := r.setMethod(ctx, client.CommandAuthNone); err != nil {
		resp.Diagnostics.AddError("Error turning off command authorization", err.Error())
	}
}
