package deskclient

import "testing"

func TestFormatInputVersionTaskURLPreservesProjectBasePath(t *testing.T) {
	cases := []struct {
		name          string
		client        Client
		wantTaskURL   string
		wantReviewURL string
	}{
		{
			name: "remote client with project path",
			client: Client{
				Remote:    true,
				Origin:    "https://desk.example",
				BaseURL:   "https://desk.example/p/demo",
				ProjectID: "demo",
			},
			wantTaskURL:   "https://desk.example/p/demo/#VRN-7",
			wantReviewURL: "https://desk.example/p/demo/#review-9",
		},
		{
			name: "remote client with trailing slash in base path",
			client: Client{
				Remote:    true,
				Origin:    "https://desk.example",
				BaseURL:   "https://desk.example/p/demo/",
				ProjectID: "demo",
			},
			wantTaskURL:   "https://desk.example/p/demo/#VRN-7",
			wantReviewURL: "https://desk.example/p/demo/#review-9",
		},
		{
			name: "remote client without project path",
			client: Client{
				Remote:  true,
				Origin:  "https://desk.example",
				BaseURL: "https://desk.example",
			},
			wantTaskURL:   "https://desk.example/#VRN-7",
			wantReviewURL: "https://desk.example/#review-9",
		},
		{
			name: "local client",
			client: Client{
				Origin:  "http://localhost:8791",
				BaseURL: "http://localhost:8791",
			},
			wantTaskURL:   "http://localhost:8791/#VRN-7",
			wantReviewURL: "http://localhost:8791/#review-9",
		},
		{
			name: "origin fallback when base URL is empty",
			client: Client{
				Origin: "http://127.0.0.1:8791/",
			},
			wantTaskURL:   "http://127.0.0.1:8791/#VRN-7",
			wantReviewURL: "http://127.0.0.1:8791/#review-9",
		},
	}

	input := InputVersion{Task: "VRN-7", Part: "R1", RequestID: 9}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := tc.client.FormatInputVersion(input)
			if got := row["task_url"]; got != tc.wantTaskURL {
				t.Errorf("task_url = %q, want %q", got, tc.wantTaskURL)
			}
			if got := row["url"]; got != tc.wantReviewURL {
				t.Errorf("url = %q, want %q", got, tc.wantReviewURL)
			}
		})
	}
}

func TestPendingRechecksTaskURLPreservesProjectBasePath(t *testing.T) {
	c := Client{
		Remote:    true,
		Origin:    "https://desk.example",
		BaseURL:   "https://desk.example/p/alpha",
		ProjectID: "alpha",
	}
	task := Task{
		ID: "VRN-42",
		InputChecks: []InputCheck{
			{
				ID:       3,
				Plan:     1,
				Part:     "R2",
				Status:   "pending",
				IsLatest: true,
				Inputs: []InputVersion{
					{Task: "VRN-7", Part: "R1", RequestID: 9},
				},
			},
		},
	}

	pending := c.PendingRechecks(task)
	if len(pending) != 1 {
		t.Fatalf("len(pending) = %d, want 1", len(pending))
	}
	inputs, ok := pending[0]["inputs"].([]Object)
	if !ok || len(inputs) != 1 {
		t.Fatalf("unexpected inputs: %#v", pending[0]["inputs"])
	}
	wantTaskURL := "https://desk.example/p/alpha/#VRN-7"
	if got := inputs[0]["task_url"]; got != wantTaskURL {
		t.Errorf("pending input task_url = %q, want %q", got, wantTaskURL)
	}
	wantReviewURL := "https://desk.example/p/alpha/#review-9"
	if got := inputs[0]["url"]; got != wantReviewURL {
		t.Errorf("pending input url = %q, want %q", got, wantReviewURL)
	}
}
