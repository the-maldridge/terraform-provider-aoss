package provider

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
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
	_ resource.ResourceWithConfigure   = (*authGroupResource)(nil)
	_ resource.ResourceWithImportState = (*authGroupResource)(nil)
)

type authGroupResource struct {
	cfg *Config
}

type authGroupModel struct {
	ID    types.String `tfsdk:"id"`
	Name  types.String `tfsdk:"name"`
	Rules types.List   `tfsdk:"rules"`
	Users types.Set    `tfsdk:"users"`
}

type authRuleModel struct {
	Command types.String `tfsdk:"command"`
	Action  types.String `tfsdk:"action"`
	Log     types.Bool   `tfsdk:"log"`
}

var authRuleAttrTypes = map[string]attr.Type{
	"command": types.StringType,
	"action":  types.StringType,
	"log":     types.BoolType,
}

// NewAuthorizationGroupResource returns the aoss_authorization_group
// resource.
func NewAuthorizationGroupResource() resource.Resource {
	return &authGroupResource{}
}

func (r *authGroupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_authorization_group"
}

func (r *authGroupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a local command-authorization group (`aaa authorization group`): an ordered list of rules matched against each command a member runs. " +
			"Rules take effect only while command authorization is enabled on the switch (see `show authorization`). " +
			"Local users and their passwords are not managed: the switch cannot move an existing user to another group without recreating it, so assign users on the switch. " +
			"Destroying a group that still has users assigned fails.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "The group name. This is also the import id.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Required:    true,
				Description: "The group name: 1-64 printable characters without double quotes or backslashes. The built-in `" + client.DefaultSecurityGroup + "` cannot be managed. Changing it replaces the group.",
				Validators: []validator.String{
					stringFunc{desc: "must be a valid group name", check: client.ValidateAuthGroupName},
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"rules": schema.ListNestedAttribute{
				Required: true,
				Description: "The rules in order; the first rule has sequence number 1. " +
					"Unchanged rules are left alone, but inserting or removing a rule re-sends every rule after it, because the switch cannot overwrite a sequence number.",
				Validators: []validator.List{
					listvalidator.SizeAtLeast(1),
				},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"command": schema.StringAttribute{
							Required:    true,
							Description: "A regular expression matched against the command line (`match-command`), without double quotes.",
							Validators: []validator.String{
								stringFunc{desc: "must be a valid match expression", check: client.ValidateMatchCommand},
							},
						},
						"action": schema.StringAttribute{
							Optional:    true,
							Computed:    true,
							Default:     stringdefault.StaticString("permit"),
							Description: "\"permit\" (default) or \"deny\".",
							Validators: []validator.String{
								stringvalidator.OneOf("permit", "deny"),
							},
						},
						"log": schema.BoolAttribute{
							Optional:    true,
							Computed:    true,
							Default:     booldefault.StaticBool(false),
							Description: "Whether a match is logged. Default false.",
						},
					},
				},
			},
			"users": schema.SetAttribute{
				ElementType: types.StringType,
				Computed:    true,
				Description: "The local users assigned to the group on the switch. Read-only.",
			},
		},
	}
}

func (r *authGroupResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.cfg = providerConfig(req.ProviderData, &resp.Diagnostics)
}

func (r *authGroupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if err := client.ValidateAuthGroupName(req.ID); err != nil {
		resp.Diagnostics.AddError("Invalid import id", "the import id must be the group name, which "+err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}

// readAuthGroup returns the named group, or nil if the switch has neither
// rules nor users for it.
func readAuthGroup(ctx context.Context, cl *session, name string) (*client.AuthGroup, error) {
	output, err := cl.Show(ctx, "show running-config")
	if err != nil {
		return nil, err
	}
	groups, err := client.ParseRunningConfigAuthGroups(output)
	if err != nil {
		return nil, err
	}
	return groups[name], nil
}

func authRulesFromModel(ctx context.Context, list types.List, diags *diag.Diagnostics) []client.AuthRule {
	var rules []authRuleModel
	diags.Append(list.ElementsAs(ctx, &rules, false)...)
	out := make([]client.AuthRule, 0, len(rules))
	for _, r := range rules {
		out = append(out, client.AuthRule{
			Command: r.Command.ValueString(),
			Permit:  r.Action.ValueString() != "deny",
			Log:     r.Log.ValueBool(),
		})
	}
	return out
}

func authGroupState(ctx context.Context, g *client.AuthGroup, diags *diag.Diagnostics) authGroupModel {
	// Rules are listed in sequence order. A group numbered with gaps by
	// hand (10, 20) reads as the same list; the next apply renumbers it.
	elems := make([]attr.Value, 0, len(g.Rules))
	for _, r := range sortedRules(g.Rules) {
		elems = append(elems, authRuleValue(r, diags))
	}
	rules, d := types.ListValue(types.ObjectType{AttrTypes: authRuleAttrTypes}, elems)
	diags.Append(d...)
	return authGroupModel{
		ID:    types.StringValue(g.Name),
		Name:  types.StringValue(g.Name),
		Rules: rules,
		Users: setOfStrings(ctx, types.StringType, g.Users, diags),
	}
}

func authRuleValue(r client.AuthRule, diags *diag.Diagnostics) attr.Value {
	action := "deny"
	if r.Permit {
		action = "permit"
	}
	v, d := types.ObjectValue(authRuleAttrTypes, map[string]attr.Value{
		"command": types.StringValue(r.Command),
		"action":  types.StringValue(action),
		"log":     types.BoolValue(r.Log),
	})
	diags.Append(d...)
	return v
}

func sortedRules(rules map[int]client.AuthRule) []client.AuthRule {
	seqs := make([]int, 0, len(rules))
	for seq := range rules {
		seqs = append(seqs, seq)
	}
	sort.Ints(seqs)
	out := make([]client.AuthRule, len(seqs))
	for i, seq := range seqs {
		out[i] = rules[seq]
	}
	return out
}

func (r *authGroupResource) write(ctx context.Context, plan tfsdkGetter, state tfsdkSetter, diags *diag.Diagnostics) {
	var m authGroupModel
	diags.Append(plan.Get(ctx, &m)...)
	if diags.HasError() {
		return
	}
	name := m.Name.ValueString()
	desired := authRulesFromModel(ctx, m.Rules, diags)
	if diags.HasError() {
		return
	}
	var after *client.AuthGroup
	err := useSwitch(ctx, r.cfg, func(cl *session) error {
		// Create reads too, so a group configured by hand is adopted
		// without re-sending identical rules.
		current, err := readAuthGroup(ctx, cl, name)
		if err != nil {
			return err
		}
		var currentRules map[int]client.AuthRule
		if current != nil {
			currentRules = current.Rules
		}
		if block := client.BuildAuthGroupConfig(name, currentRules, desired); block != "" {
			if err := cl.SendConfig(ctx, block); err != nil {
				return err
			}
		}
		if after, err = readAuthGroup(ctx, cl, name); err != nil {
			return err
		}
		var afterRules map[int]client.AuthRule
		if after != nil {
			afterRules = after.Rules
		}
		if diff := client.AuthRulesDiff(name, afterRules, desired); len(diff) > 0 {
			return fmt.Errorf("authorization group %q on the switch does not match the configured rules after the change:\n%s", name, strings.Join(diff, "\n"))
		}
		return nil
	})
	if err != nil {
		diags.AddError("Error configuring authorization group", err.Error())
		return
	}
	m.ID = types.StringValue(name)
	m.Users = setOfStrings(ctx, types.StringType, after.Users, diags)
	if diags.HasError() {
		return
	}
	diags.Append(state.Set(ctx, &m)...)
}

func (r *authGroupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.write(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *authGroupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.write(ctx, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *authGroupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m authGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := m.ID.ValueString()
	var g *client.AuthGroup
	err := useSwitch(ctx, r.cfg, func(cl *session) error {
		var err error
		g, err = readAuthGroup(ctx, cl, name)
		return err
	})
	if err != nil {
		resp.Diagnostics.AddError("Error reading authorization group", err.Error())
		return
	}
	if g == nil || len(g.Rules) == 0 {
		resp.State.RemoveResource(ctx)
		return
	}
	state := authGroupState(ctx, g, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *authGroupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m authGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := m.ID.ValueString()
	err := useSwitch(ctx, r.cfg, func(cl *session) error {
		g, err := readAuthGroup(ctx, cl, name)
		if err != nil || g == nil {
			return err
		}
		if len(g.Users) > 0 {
			return fmt.Errorf("authorization group %q still has local users: %s; reassign or remove them on the switch first", name, strings.Join(g.Users, ", "))
		}
		if block := client.BuildAuthGroupConfig(name, g.Rules, nil); block != "" {
			if err := cl.SendConfig(ctx, block); err != nil {
				return err
			}
		}
		after, err := readAuthGroup(ctx, cl, name)
		if err != nil {
			return err
		}
		if after != nil && len(after.Rules) > 0 {
			return fmt.Errorf("authorization group %q still has %d rules after delete", name, len(after.Rules))
		}
		return nil
	})
	if err != nil {
		resp.Diagnostics.AddError("Error removing authorization group", err.Error())
	}
}
