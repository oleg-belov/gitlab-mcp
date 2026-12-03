package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// promptsPolicy configures the organization workflow document so the
// customization path is exercised end to end.
const promptsPolicy = `
schemaVersion: 2
profile: stdio
connection:
  gitlabUrl: https://gitlab.example.internal
  tokenEnv: GITLAB_MCP_TOKEN
policy:
  defaults:
    operations: [read]
  projects:
    platform/sandbox:
      targets:
        allowed: [main]
workflow:
  reviewPrompt: workflow/review.md
  projects:
    platform/sandbox:
      mrTemplate: .gitlab/merge_request_templates/Default.md
      mrTemplateRef: main
`

const orgReviewDoc = "IyBPcmdhbml6YXRpb24gcmV2aWV3IHdvcmtmbG93CkNoZWNrIHRoZSBjaGFuZ2UtcmlzayBtYXRyaXggYmVmb3JlIHJldmlld2luZy4="

// decodes to "# Organization review workflow\nCheck the change-risk matrix before reviewing."

func newPromptsHarness(t *testing.T, f *fakeGitLab, policy string) *harness {
	t.Helper()
	h := newHarness(t, f, f.handler(), policy)

	server := mcp.NewServer(&mcp.Implementation{Name: "gitlab-mcp-test", Version: "test"}, nil)
	Register(server, h.deps)
	RegisterPrompts(server, h.deps)

	st, ct := mcp.NewInMemoryTransports()
	go func() { _ = server.Run(context.Background(), st) }()
	mc := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := mc.Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	h.client = session
	return h
}

// TestPromptsDiscoveredAndGrounded: a second agent discovers the three
// default workflows and gets policy-grounded instructions.
func TestPromptsDiscoveredAndGrounded(t *testing.T) {
	h := newPromptsHarness(t, &fakeGitLab{
		projects: map[string]int{"platform/sandbox": 30},
		branches: map[string]fakeBranch{},
		files: map[string]fakeFile{
			"main:workflow/review.md": {content: orgReviewDoc, sha: "org1", commitID: "c1"},
		},
	}, promptsPolicy)

	list, err := h.client.ListPrompts(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListPrompts: %v", err)
	}
	found := map[string]bool{}
	for _, p := range list.Prompts {
		found[p.Name] = true
	}
	for _, want := range []string{"open_or_update_mr", "review_mr", "verify_review_comment"} {
		if !found[want] {
			t.Fatalf("prompt %q not discovered", want)
		}
	}

	res, err := h.client.GetPrompt(context.Background(), &mcp.GetPromptParams{
		Name:      "open_or_update_mr",
		Arguments: map[string]string{"project": "platform/sandbox", "source_branch": "feature"},
	})
	if err != nil {
		t.Fatalf("GetPrompt: %v", err)
	}
	text := res.Messages[0].Content.(*mcp.TextContent).Text
	for _, want := range []string{
		"platform/sandbox", "main", // policy-resolved target
		"compare", "get_mr_template", "stage_create_mr", // tool grounding
		"change-risk matrix", // the organization's own workflow step
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("prompt text missing %q:\n%s", want, text)
		}
	}

	// Review instructions bring both kinds of discussions into report-only review.
	res, err = h.client.GetPrompt(context.Background(), &mcp.GetPromptParams{
		Name:      "review_mr",
		Arguments: map[string]string{"project": "platform/sandbox", "mr_iid": "1"},
	})
	if err != nil {
		t.Fatalf("GetPrompt(review): %v", err)
	}
	text = res.Messages[0].Content.(*mcp.TextContent).Text
	for _, want := range []string{
		"get_merge_request", "description", "get_mr_diff", "base_sha", "head_sha",
		"list_mr_discussions", "open and resolved", "underlying issue",
		"Leave resolved issues closed", "missing or truncated", "[P0]",
		"Report findings in chat by default", "explicitly asks to post",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("review prompt missing %q", want)
		}
	}
	_, err = h.client.GetPrompt(context.Background(), &mcp.GetPromptParams{
		Name:      "review_mr",
		Arguments: map[string]string{"project": "outside/allowlist", "mr_iid": "1"},
	})
	if err == nil || !strings.Contains(err.Error(), "allowlist") {
		t.Fatalf("review prompt outside the allowlist: %v", err)
	}

	// Missing required arguments fail cleanly.
	if _, err := h.client.GetPrompt(context.Background(), &mcp.GetPromptParams{
		Name:      "verify_review_comment",
		Arguments: map[string]string{"project": "platform/sandbox"},
	}); err == nil {
		t.Fatal("missing discussion_id must fail")
	}
}

// pausedPromptsPolicy keeps the organization workflow document configured for
// a project whose operations are explicitly empty (operator-paused), so the
// prompt path is exercised where it would fetch repository content.
const pausedPromptsPolicy = `
schemaVersion: 2
profile: stdio
connection:
  gitlabUrl: https://gitlab.example.internal
  tokenEnv: GITLAB_MCP_TOKEN
policy:
  defaults:
    operations: [read]
  projects:
    platform/paused:
      operations: []
      targets:
        allowed: [main]
workflow:
  reviewPrompt: workflow/review.md
`

// TestPromptsDenyPausedProject: a listed project with operations: [] must
// fail the prompt like any read tool — and without a single GitLab API call,
// even though workflow.reviewPrompt points at a file that exists in the fake.
func TestPromptsDenyPausedProject(t *testing.T) {
	f := &fakeGitLab{
		projects: map[string]int{"platform/paused": 30},
		branches: map[string]fakeBranch{},
		files: map[string]fakeFile{
			"main:workflow/review.md": {content: orgReviewDoc, sha: "org1", commitID: "c1"},
		},
	}
	h := newPromptsHarness(t, f, pausedPromptsPolicy)

	before := f.calls()
	_, err := h.client.GetPrompt(context.Background(), &mcp.GetPromptParams{
		Name:      "review_mr",
		Arguments: map[string]string{"project": "platform/paused", "mr_iid": "1"},
	})
	if err == nil || !strings.Contains(err.Error(), "not permitted") {
		t.Fatalf("paused project must fail the prompt with a policy denial, got: %v", err)
	}
	if got := f.calls(); got != before {
		t.Fatalf("denied prompt must not reach GitLab, saw %d API calls", got-before)
	}
}
