package protocol

import (
	"encoding/json"
	"testing"
	"time"
)

// golden091 is what a v0.9.1 agent sends for v091Request (captured from the
// v0.9.1 code): the fields added in v0.9.2 change nothing while unset.
const golden091 = `{"schema":2,"client":{"version":"0.9.1","os":"linux","os_version":"24.04","arch":"amd64","mode":"tray"},"device":{"id":"dev-a","hostname":"TEST-PC-A","os_user":"user-a"},"machine":{"key":"0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a","source":"os"},"event":"uninstall","providers":[{"provider":"claude","account":{"key":"acc-1","email":"user-a@example.com","display_name":null,"organization_name":null,"organization_type":null,"subscription_type":"max","rate_limit_tier":null,"plan_type":null},"auth":{"state":"ok","token_expires_at":"2026-01-05T17:00:00.000Z"},"parse_problem":null,"results":[{"account_key":"acc-1","fetched_at":"2026-01-05T17:00:00.000Z","http_status":429,"usage":null,"source":null,"cli_version":null,"detail":null,"retry_after_seconds":30}],"want_fresh":true},{"provider":"codex","account":null,"auth":{"state":"not_signed_in","token_expires_at":null},"parse_problem":"no_weekly","results":[],"want_fresh":false}]}`

func v091Request() RequestV2 {
	ev := EventUninstall
	exp := Time{time.Date(2026, 1, 5, 17, 0, 0, 0, time.UTC)}
	secs := 30
	return RequestV2{Schema: SchemaV2,
		Client:  ClientInfo{Version: "0.9.1", OS: "linux", OSVersion: "24.04", Arch: "amd64", Mode: "tray"},
		Device:  DeviceInfo{ID: "dev-a", Hostname: "TEST-PC-A", OSUser: "user-a"},
		Machine: &MachineInfo{Key: "0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a", Source: "os"}, Event: &ev,
		Providers: []ProviderBlock{
			{Provider: "claude", Account: &AccountV2{Key: "acc-1", Email: "user-a@example.com", SubscriptionType: "max"},
				Auth: AuthV2{State: "ok", TokenExpiresAt: &exp}, WantFresh: true,
				Results: []ResultV2{{AccountKey: "acc-1", FetchedAt: exp, HTTPStatus: 429, RetryAfterSeconds: &secs}}},
			{Provider: "codex", Auth: AuthV2{State: "not_signed_in"}, ParseProblem: "no_weekly"},
		}}
}

func TestNewFieldsOmittedWhenUnset(t *testing.T) {
	b, err := json.Marshal(v091Request())
	must(t, err)
	if string(b) != golden091 {
		t.Fatalf("got\n%s\nwant\n%s", b, golden091)
	}
	// schema 1 never carries the clock offset
	b, err = json.Marshal(Request{Schema: Schema, Client: ClientInfo{Version: "0.9.2", OS: "linux"}})
	must(t, err)
	if want := `{"schema":1,"client":{"version":"0.9.2","os":"linux","os_version":null,"arch":null,"mode":null},"device":{"id":"","hostname":null,"os_user":null},"account":null,"auth":{"state":"","token_expires_at":null},"results":[],"want_fresh":false}`; string(b) != want {
		t.Fatalf("schema 1: %s", b)
	}
}

func TestNewFieldsWhenSet(t *testing.T) {
	r := v091Request()
	off := int64(32_400_000)
	yes := true
	r.Client.ClockOffsetMS = &off
	r.Providers[0].Auth.CanRenew = &yes
	r.Providers[0].Auth.RenewProblem = "no_cli"
	r = StoppingRequest(r)
	b, err := json.Marshal(r)
	must(t, err)
	var g struct {
		Client struct {
			ClockOffsetMS *int64 `json:"clock_offset_ms"`
		} `json:"client"`
		Event     string `json:"event"`
		Providers []struct {
			Auth   map[string]any `json:"auth"`
			Result []any          `json:"results"`
		} `json:"providers"`
	}
	must(t, json.Unmarshal(b, &g))
	eq(t, *g.Client.ClockOffsetMS, int64(32_400_000))
	eq(t, g.Event, "stopping")
	eq(t, g.Providers[0].Auth["can_renew"], any(true))
	eq(t, g.Providers[0].Auth["renew_problem"], any("no_cli"))
	eq(t, len(g.Providers), 2) // the same blocks
	eq(t, len(g.Providers[0].Result), 1)
	// StoppingRequest does not touch the request it was given
	eq(t, *v091Request().Event, EventUninstall)
}

func TestReadsReplyWithAndWithoutNewFields(t *testing.T) {
	old := `{"providers":[{"provider":"claude","role":"standby","fetch_now":false,"latest":{"fetched_at":"2026-01-05T09:00:04.000Z","source":null,"usage":{}},"peers":{"devices":1,"pcs":1,"poller_hostname":null},"problem":null}],"next_sync_seconds":60,"server_urls":[],"client_latest_version":null}`
	var r ResponseV2
	must(t, json.Unmarshal([]byte(old), &r))
	eq(t, r.ServerTime, "")
	eq(t, r.Providers[0].FetchState, "")
	eq(t, r.Providers[0].FetchExcluded, false)
	eq(t, r.Providers[0].Latest.EffectiveAt, (*string)(nil))

	now := `{"providers":[{"provider":"claude","role":"standby","fetch_now":false,"fetch_state":"stopped","fetch_excluded":true,"latest":{"fetched_at":"2026-01-05T09:00:04.000Z","effective_at":"2026-01-05T09:00:05.000Z","source":null,"usage":{}},"peers":{"devices":1,"pcs":1,"poller_hostname":null},"problem":null},{"provider":"codex","role":"standby","fetch_now":false,"fetch_state":null,"latest":{"fetched_at":"2026-01-05T09:00:04.000Z","effective_at":null,"usage":{}},"peers":{"devices":1,"pcs":1}}],"next_sync_seconds":60,"server_urls":[],"client_latest_version":null,"server_time":"2026-01-05T09:00:06.123Z"}`
	r = ResponseV2{}
	must(t, json.Unmarshal([]byte(now), &r))
	eq(t, r.ServerTime, "2026-01-05T09:00:06.123Z")
	eq(t, r.Providers[0].FetchState, "stopped")
	eq(t, r.Providers[0].FetchExcluded, true)
	eq(t, *r.Providers[0].Latest.EffectiveAt, "2026-01-05T09:00:05.000Z")
	eq(t, r.Providers[1].FetchState, "")
	eq(t, r.Providers[1].Latest.EffectiveAt, (*string)(nil))
	eq(t, EventStopping, "stopping")
}
