package provider

import (
	"context"
	"errors"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
)

type savedPlaylistRow struct {
	ID        int64  `json:"id" tfsdk:"id"`
	Name      string `json:"name" tfsdk:"name"`
	ItemCount *int64 `json:"item_count" tfsdk:"item_count"`
}

func (row savedPlaylistRow) valid() bool {
	return row.ID > 0 && strings.TrimSpace(row.Name) != "" && row.ItemCount != nil && *row.ItemCount >= 0
}

func (c *client) savedPlaylists(ctx context.Context) ([]savedPlaylistRow, error) {
	var rows []savedPlaylistRow
	if err := c.do(ctx, "GET", "/saved_playlists", nil, &rows); err != nil {
		return nil, err
	}
	seen := make(map[int64]bool, len(rows))
	for _, row := range rows {
		if !row.valid() || seen[row.ID] {
			return nil, errors.New("TRMNL returned invalid saved playlist metadata or a duplicate ID")
		}
		seen[row.ID] = true
	}
	return rows, nil
}

type savedPlaylistsSource struct{ inventorySource }

var _ datasource.DataSourceWithConfigure = (*savedPlaylistsSource)(nil)

func newSavedPlaylistsSource() datasource.DataSource {
	return &savedPlaylistsSource{inventorySource{name: "saved_playlists"}}
}

func (*savedPlaylistsSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Saved playlists in the TRMNL account, newest first.",
		Attributes: map[string]schema.Attribute{
			"items": schema.ListNestedAttribute{
				Computed:    true,
				Description: "Saved playlist metadata in API order.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":         schema.Int64Attribute{Computed: true, Description: "Saved playlist ID."},
					"name":       schema.StringAttribute{Computed: true, Description: "Saved playlist name."},
					"item_count": schema.Int64Attribute{Computed: true, Description: "Number of items in this saved playlist."},
				}},
			},
		},
	}
}

func (d *savedPlaylistsSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	rows, err := d.client.savedPlaylists(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Cannot list saved playlists", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, struct {
		Items []savedPlaylistRow `tfsdk:"items"`
	}{rows})...)
}
