package mcptool_test

import (
	"context"
	"net/http"

	"github.com/entur/go-mcpkit"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/entur/go-runatal"
	"github.com/entur/go-runatal/mcptool"
	"github.com/entur/go-runatal/refresh"
)

// The host's parts, stubbed here. Each is a real decision of the host: who is authenticated, who may write, the
// verified identity namespace, which clients' confirmation counts, the sink, and a key secret of 32 to 64 random
// bytes held by the host, the same on every replica.
var (
	authenticate   func(http.Handler) http.Handler
	authorizeWrite func(ctx context.Context, tool string) error
	principal      func(ctx context.Context) (string, error)
	trustClient    func(ctx context.Context) error
	save           func(ctx context.Context, s runatal.Suggestion) error
	keySecret      []byte
)

// Serving add_word_suggestion: it requires approval of its exact text (go-mcpkit ADR 0005), so it registers only on a
// protected endpoint whose write policy has Approval, with AllowWrites and the host's texts for the three approval
// refusals. Read-only endpoints get a second package without SaveSuggestion.
func ExamplePackage_approvedWrites() {
	store, err := refresh.NewStore(nil /* the host's refresh.Source */, refresh.Config{View: runatal.InternalView})
	if err != nil {
		return
	}
	rule, err := mcpkit.UntrustedDataRule(mcpkit.English, "a word result", "", "")
	if err != nil {
		return
	}
	b := mcpkit.New(mcpkit.Options{})
	ep, err := b.Endpoint("suggestions", mcpkit.EndpointOptions{
		Implementation: mcp.Implementation{Name: "example-host", Version: "1"},
		Access:         mcpkit.Protected(authenticate, "word suggestions need a signed-in user"),
		Instructions:   rule,
		Writes: &mcpkit.WritePolicy{
			Authorize: authorizeWrite,
			Approval: &mcpkit.Approval{
				Audience:    "example-host/production",
				Epoch:       "1",
				Keys:        []mcpkit.ApprovalKey{{ID: "k1", Secret: keySecret}},
				Principal:   principal,
				TrustClient: trustClient,
				Question:    "I approve submitting exactly this text for review",
			},
		},
	})
	if err != nil {
		return
	}
	p, err := mcptool.Package(store, runatal.InternalView, mcptool.Options{SaveSuggestion: save})
	if err != nil {
		return
	}
	_ = ep.AddPackage(p, mcpkit.HostPolicy{AllowWrites: true, Failures: []mcpkit.Summary{
		{Class: mcpkit.ErrApprovalUnavailable, Text: "This client cannot ask you to approve the text, so this attempt " +
			"submitted nothing. Use a client that supports approval."},
		{Class: mcpkit.ErrApprovalDeclined, Text: "The text was not approved, so this attempt submitted nothing."},
		{Class: mcpkit.ErrApprovalInvalid, Text: "The approval could not be used, for example because it expired, " +
			"so this attempt submitted nothing."},
	}})
}
