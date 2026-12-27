package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	scheduleBody = `{"week_schedules":[{"week_days":[1,2],"start_time":"09:00","end_time":"17:00"},{"week_days":[6],"start_time":"13:00","end_time":"14:00"}],"important":false}`
	scheduleGet  = "GET /api/playlists/items/301/schedule"
	schedulePut  = "PUT /api/playlists/items/301/schedule"
	always       = `{"week_schedules":[],"date_range":null,"always_active":true,"important":false}`
	windows      = `{"week_schedules":[{"week_days":[6],"start_time":"13:00","end_time":"14:00"},{"week_days":[2,1],"start_time":"09:00","end_time":"17:00"}],"date_range":null,"always_active":false,"important":false}`
)

func schedulePlan(t *testing.T, r *scheduleResource, windows []weekWindow) tfsdk.Plan {
	t.Helper()
	var resp resource.SchemaResponse
	r.Schema(t.Context(), resource.SchemaRequest{}, &resp)
	if d := resp.Schema.ValidateImplementation(t.Context()); d.HasError() {
		t.Fatal(d)
	}
	p := tfsdk.Plan{Schema: resp.Schema}
	if d := p.Set(t.Context(), scheduleModel{ItemID: 301, Windows: windows, Important: new(false)}); d.HasError() {
		t.Fatal(d)
	}
	return p
}

func TestScheduleLifecycle(t *testing.T) {
	r := &scheduleResource{playlistFixture(t,
		playlistExchange{request: scheduleGet, data: always},
		playlistExchange{request: schedulePut, body: scheduleBody, data: windows},
		playlistExchange{request: scheduleGet, data: windows},
		playlistExchange{request: scheduleGet, data: windows},
		playlistExchange{request: scheduleGet, data: windows},
		playlistExchange{request: schedulePut, body: `{"week_schedules":[],"important":false}`, data: always},
		playlistExchange{request: scheduleGet, status: 404},
	).resourceBase}
	ctx := t.Context()
	plan := schedulePlan(t, r, []weekWindow{{[]int64{1, 2}, "09:00", "17:00"}, {[]int64{6}, "13:00", "14:00"}})
	create := resource.CreateResponse{State: tfsdk.State{Schema: plan.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &create)
	if create.Diagnostics.HasError() || !create.State.Raw.Equal(plan.Raw) {
		t.Fatalf("create: %v %s", create.Diagnostics, create.State.Raw)
	}
	imported := resource.ImportStateResponse{State: tfsdk.State{Schema: plan.Schema}}
	imported.State.RemoveResource(ctx)
	r.ImportState(ctx, resource.ImportStateRequest{ID: "301"}, &imported)
	if imported.Diagnostics.HasError() {
		t.Fatal(imported.Diagnostics)
	}
	read := resource.ReadResponse{State: imported.State}
	r.Read(ctx, resource.ReadRequest{State: imported.State}, &read)
	if read.Diagnostics.HasError() || !read.State.Raw.Equal(plan.Raw) {
		t.Fatalf("read: %v %s", read.Diagnostics, read.State.Raw)
	}
	clear := schedulePlan(t, r, []weekWindow{})
	for _, p := range []tfsdk.Plan{plan, clear} {
		update := resource.UpdateResponse{State: read.State}
		r.Update(ctx, resource.UpdateRequest{Plan: p, State: read.State}, &update)
		if update.Diagnostics.HasError() || !update.State.Raw.Equal(p.Raw) {
			t.Fatalf("update: %v %s", update.Diagnostics, update.State.Raw)
		}
		read.State = update.State
	}
	r.Read(ctx, resource.ReadRequest{State: read.State}, &read)
	if read.Diagnostics.HasError() || !read.State.Raw.IsNull() {
		t.Fatal("missing playlist item still in state")
	}
}

func TestScheduleDateRangeLifecycle(t *testing.T) {
	const (
		open       = `{"start_on":"2027-01-15","end_on":null,"repeats_yearly":false}`
		openBody   = `{"week_schedules":[],"important":true,"date_range":` + open + `}`
		openData   = `{"week_schedules":[],"important":true,"date_range":` + open + `,"always_active":false}`
		yearly     = `{"start_on":"2027-12-20","end_on":"2027-01-05","repeats_yearly":true}`
		weekly     = `{"week_schedules":[{"week_days":[1],"start_time":"09:00","end_time":"12:00"}],"important":false,`
		yearlyData = weekly + `"date_range":` + yearly + `,"always_active":false}`
	)
	r := &scheduleResource{playlistFixture(t,
		playlistExchange{request: scheduleGet, data: always},
		playlistExchange{request: schedulePut, body: openBody, data: openData},
		playlistExchange{request: scheduleGet, data: openData},
		playlistExchange{request: scheduleGet, data: openData},
		playlistExchange{request: scheduleGet, data: openData},
		playlistExchange{request: schedulePut, body: weekly + `"date_range":` + yearly + `}`, data: yearlyData},
		playlistExchange{request: scheduleGet, data: yearlyData},
		playlistExchange{request: schedulePut, body: weekly + `"date_range":null}`, data: weekly + `"date_range":null,"always_active":false}`},
	).resourceBase}
	ctx := t.Context()
	plan := schedulePlan(t, r, []weekWindow{})
	if d := plan.SetAttribute(ctx, path.Root("date_range"), scheduleDateRange{StartOn: new("2027-01-15"), RepeatsYearly: new(false)}); d.HasError() {
		t.Fatal(d)
	}
	if d := plan.SetAttribute(ctx, path.Root("important"), true); d.HasError() {
		t.Fatal(d)
	}
	// The second create adopts the matching schedule without another PUT.
	for range 2 {
		create := resource.CreateResponse{State: tfsdk.State{Schema: plan.Schema}}
		r.Create(ctx, resource.CreateRequest{Plan: plan}, &create)
		if create.Diagnostics.HasError() || !create.State.Raw.Equal(plan.Raw) {
			t.Fatalf("create: %v %s", create.Diagnostics, create.State.Raw)
		}
	}
	imported := resource.ImportStateResponse{State: tfsdk.State{Schema: plan.Schema}}
	imported.State.RemoveResource(ctx)
	r.ImportState(ctx, resource.ImportStateRequest{ID: "301"}, &imported)
	if imported.Diagnostics.HasError() {
		t.Fatal(imported.Diagnostics)
	}
	read := resource.ReadResponse{State: imported.State}
	r.Read(ctx, resource.ReadRequest{State: imported.State}, &read)
	if read.Diagnostics.HasError() || !read.State.Raw.Equal(plan.Raw) {
		t.Fatalf("read: %v %s", read.Diagnostics, read.State.Raw)
	}
	windows := []weekWindow{{[]int64{1}, "09:00", "12:00"}}
	repeat := schedulePlan(t, r, windows)
	if d := repeat.SetAttribute(ctx, path.Root("date_range"), scheduleDateRange{StartOn: new("2027-12-20"), EndOn: new("2027-01-05"), RepeatsYearly: new(true)}); d.HasError() {
		t.Fatal(d)
	}
	for _, p := range []tfsdk.Plan{repeat, schedulePlan(t, r, windows)} {
		update := resource.UpdateResponse{State: read.State}
		r.Update(ctx, resource.UpdateRequest{Plan: p, State: read.State}, &update)
		if update.Diagnostics.HasError() || !update.State.Raw.Equal(p.Raw) {
			t.Fatalf("update: %v %s", update.Diagnostics, update.State.Raw)
		}
		read.State = update.State
	}
}

func TestScheduleConcurrentDateChange(t *testing.T) {
	const changed = `{"week_schedules":[],"important":false,"always_active":false,"date_range":{"start_on":null,"end_on":"2027-01-31","repeats_yearly":false}}`
	r := &scheduleResource{playlistFixture(t, playlistExchange{request: scheduleGet, data: changed}).resourceBase}
	prior := schedulePlan(t, r, []weekWindow{})
	if d := prior.SetAttribute(t.Context(), path.Root("date_range"), scheduleDateRange{EndOn: new("2027-01-30"), RepeatsYearly: new(false)}); d.HasError() {
		t.Fatal(d)
	}
	var resp resource.UpdateResponse
	r.Update(t.Context(), resource.UpdateRequest{Plan: schedulePlan(t, r, []weekWindow{}), State: tfsdk.State{Schema: prior.Schema, Raw: prior.Raw}}, &resp)
	if !resp.Diagnostics.HasError() || resp.Diagnostics[0].Summary() != "Playlist item schedule changed" {
		t.Fatalf("expected a concurrent change error, got %v", resp.Diagnostics)
	}
}

func TestScheduleDateRangeValidation(t *testing.T) {
	r := newScheduleResource().(*scheduleResource)
	ctx := t.Context()
	for _, tc := range []struct {
		name    string
		dates   scheduleDateRange
		invalid bool
	}{
		{"no dates", scheduleDateRange{}, true},
		{"start only", scheduleDateRange{StartOn: new("2028-02-29")}, false},
		{"end only", scheduleDateRange{EndOn: new("2027-01-31")}, false},
		{"one day", scheduleDateRange{StartOn: new("2027-01-01"), EndOn: new("2027-01-01")}, false},
		{"invalid leap day", scheduleDateRange{StartOn: new("2027-02-29")}, true},
		{"invalid end", scheduleDateRange{EndOn: new("2027-04-31")}, true},
		{"invalid format", scheduleDateRange{StartOn: new("2027-1-01")}, true},
		{"empty string", scheduleDateRange{EndOn: new("")}, true},
		{"reversed", scheduleDateRange{StartOn: new("2027-12-20"), EndOn: new("2027-01-05")}, true},
		{"wrap yearly", scheduleDateRange{StartOn: new("2027-12-20"), EndOn: new("2027-01-05"), RepeatsYearly: new(true)}, false},
		{"yearly without start", scheduleDateRange{EndOn: new("2027-01-05"), RepeatsYearly: new(true)}, true},
		{"yearly without end", scheduleDateRange{StartOn: new("2027-12-20"), RepeatsYearly: new(true)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := schedulePlan(t, r, []weekWindow{})
			if d := p.SetAttribute(ctx, path.Root("item_id"), types.Int64Unknown()); d.HasError() {
				t.Fatal(d)
			}
			if d := p.SetAttribute(ctx, path.Root("date_range"), tc.dates); d.HasError() {
				t.Fatal(d)
			}
			if d := p.SetAttribute(ctx, path.Root("important"), true); d.HasError() {
				t.Fatal(d)
			}
			var resp resource.ValidateConfigResponse
			r.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config{Raw: p.Raw, Schema: p.Schema}}, &resp)
			if resp.Diagnostics.HasError() != tc.invalid {
				t.Fatalf("expected invalid=%t, got %v", tc.invalid, resp.Diagnostics)
			}
		})
	}
}

func TestScheduleProtectsExistingWindows(t *testing.T) {
	for _, tc := range []struct{ name, data string }{
		{"custom schedule", windows},
		{"date range", `{"week_schedules":[],"important":false,"always_active":false,"date_range":{"start_on":"2025-01-01"}}`},
		{"empty date range", `{"week_schedules":[],"important":false,"always_active":false,"date_range":{}}`},
		{"dates marked always active", `{"week_schedules":[],"important":false,"always_active":true,"date_range":{"end_on":"2027-01-15"}}`},
		{"missing date range", `{"week_schedules":[],"important":false,"always_active":true}`},
		{"missing windows", `{"important":false,"always_active":true,"date_range":null}`},
		{"missing important", `{"week_schedules":[],"always_active":true,"date_range":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &scheduleResource{playlistFixture(t, playlistExchange{request: scheduleGet, data: tc.data}).resourceBase}
			plan := schedulePlan(t, r, []weekWindow{})
			var resp resource.CreateResponse
			r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &resp)
			if !resp.Diagnostics.HasError() {
				t.Error("expected refusal")
			} else if tc.name == "date range" && resp.Diagnostics[0].Summary() != "Existing playlist item schedule" {
				t.Fatalf("expected an import requirement, got %v", resp.Diagnostics)
			}
		})
	}
}

func TestScheduleConcurrentChange(t *testing.T) {
	r := &scheduleResource{playlistFixture(t, playlistExchange{request: scheduleGet, data: windows}).resourceBase}
	prior := schedulePlan(t, r, []weekWindow{{[]int64{3}, "12:00", "13:00"}})
	var resp resource.UpdateResponse
	r.Update(t.Context(), resource.UpdateRequest{Plan: schedulePlan(t, r, []weekWindow{}), State: tfsdk.State{Schema: prior.Schema, Raw: prior.Raw}}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Error("expected refusal")
	}
}

func TestInvalidSchedule(t *testing.T) {
	for _, w := range []weekWindow{
		{nil, "09:00", "12:00"}, {[]int64{-1}, "09:00", "12:00"}, {[]int64{7}, "09:00", "12:00"},
		{[]int64{1}, "9:00", "12:00"}, {[]int64{1}, "08:60", "12:00"}, {[]int64{1}, "09:00", "24:00"},
	} {
		m := scheduleModel{ItemID: 301, Windows: []weekWindow{w}}
		if m.normalize() == nil {
			t.Errorf("accepted invalid window %+v", w)
		}
	}
	m := scheduleModel{ItemID: 301, Windows: []weekWindow{}, Important: new(true)}
	if m.normalize() == nil {
		t.Error("accepted always important")
	}
}

func TestScheduleValidateBeforeItemCreation(t *testing.T) {
	r := newScheduleResource().(*scheduleResource)
	for _, start := range []string{"09:00", "09:90"} {
		p := schedulePlan(t, r, []weekWindow{{[]int64{0}, start, "11:00"}})
		if d := p.SetAttribute(t.Context(), path.Root("item_id"), types.Int64Unknown()); d.HasError() {
			t.Fatal(d)
		}
		if d := p.SetAttribute(t.Context(), path.Root("important"), types.BoolNull()); d.HasError() {
			t.Fatal(d)
		}
		var resp resource.ValidateConfigResponse
		r.ValidateConfig(t.Context(), resource.ValidateConfigRequest{Config: tfsdk.Config{Raw: p.Raw, Schema: p.Schema}}, &resp)
		if resp.Diagnostics.HasError() != (start == "09:90") {
			t.Fatalf("start %s: %v", start, resp.Diagnostics)
		}
	}
}

func TestScheduleAdoptAndCheckWrite(t *testing.T) {
	r := &scheduleResource{playlistFixture(t,
		playlistExchange{request: scheduleGet, data: windows},
		playlistExchange{request: scheduleGet, data: always},
		playlistExchange{request: schedulePut, body: scheduleBody, data: always},
	).resourceBase}
	p := schedulePlan(t, r, []weekWindow{{[]int64{1, 2}, "09:00", "17:00"}, {[]int64{6}, "13:00", "14:00"}})
	for _, fail := range []bool{false, true} {
		resp := resource.CreateResponse{State: tfsdk.State{Schema: p.Schema}}
		r.Create(t.Context(), resource.CreateRequest{Plan: p}, &resp)
		if resp.Diagnostics.HasError() != fail {
			t.Fatalf("expected failure %t, got %v", fail, resp.Diagnostics)
		}
	}
}
