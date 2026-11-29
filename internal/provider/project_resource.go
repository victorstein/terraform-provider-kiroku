package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
)

type projectResource struct{}

func newProjectResource() resource.Resource { return &projectResource{} }

func (r *projectResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (r *projectResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{Attributes: map[string]schema.Attribute{"slug": schema.StringAttribute{Required: true}}}
}

func (r *projectResource) Create(context.Context, resource.CreateRequest, *resource.CreateResponse) {}

func (r *projectResource) Read(context.Context, resource.ReadRequest, *resource.ReadResponse) {}

func (r *projectResource) Update(context.Context, resource.UpdateRequest, *resource.UpdateResponse) {}

func (r *projectResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}
