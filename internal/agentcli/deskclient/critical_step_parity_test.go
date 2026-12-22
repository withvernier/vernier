package deskclient_test

import (
	"testing"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/schedule"
)

func TestCriticalStepParityWithSchedule(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		nilRef bool
		status string
		letter int64
		want   string
	}{
		{name: "nil_ref", nilRef: true, want: ""},
		{name: "approved", status: "approved", want: ""},
		{name: "approved_with_letter", status: "approved", letter: 42, want: ""},
		{name: "pending", status: "pending", want: "wait_critical"},
		{name: "pending_with_letter", status: "pending", letter: 7, want: "wait_critical"},
		{name: "returned", status: "returned", want: "request_critical"},
		{name: "returned_with_letter", status: "returned", letter: 8, want: "request_critical"},
		{name: "renew", status: "renew", want: "request_critical"},
		{name: "renew_with_letter", status: "renew", letter: 9, want: "request_critical"},
		{name: "unauthorized", status: "unauthorized", want: "check_authority"},
		{name: "unauthorized_with_letter", status: "unauthorized", letter: 10, want: "check_authority"},
		{name: "dismissed", status: "dismissed", want: "inspect"},
		{name: "cancelled", status: "cancelled", want: "inspect"},
		{name: "empty_status", status: "", want: "inspect"},
		{name: "obsolete", status: "obsolete", want: "inspect"},
		{name: "answered", status: "answered", want: "inspect"},
		{name: "unknown_arbitrary", status: "custom_status", want: "inspect"},
		{name: "upper_approved", status: "APPROVED", want: "inspect"},
		{name: "mixed_pending", status: "Pending", want: "inspect"},
		{name: "mixed_returned", status: "Returned", want: "inspect"},
		{name: "upper_renew", status: "RENEW", want: "inspect"},
		{name: "upper_unauthorized", status: "UNAUTHORIZED", want: "inspect"},
		{name: "spaces_approved", status: " approved ", want: "inspect"},
		{name: "spaces_pending", status: " pending ", want: "inspect"},
		{name: "spaces_returned", status: " returned ", want: "inspect"},
		{name: "newline_renew", status: "renew\n", want: "inspect"},
		{name: "tab_unauthorized", status: "\tunauthorized\t", want: "inspect"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var clientPart deskclient.Part
			var schedPart schedule.PartSpec
			if !tc.nilRef {
				clientPart.Critical = &deskclient.CriticalRef{Letter: tc.letter, Status: tc.status}
				schedPart.Critical = &schedule.CriticalRef{Letter: tc.letter, Status: tc.status}
			}

			gotClient := clientPart.CriticalStep()
			gotSchedule := schedPart.CriticalStep()

			if gotClient != gotSchedule {
				t.Errorf("CriticalStep drift for status=%q (nilRef=%v): deskclient=%q != schedule=%q",
					tc.status, tc.nilRef, gotClient, gotSchedule)
			}
			if gotClient != tc.want {
				t.Errorf("deskclient.Part.CriticalStep(%q, nilRef=%v) = %q, want %q",
					tc.status, tc.nilRef, gotClient, tc.want)
			}
			if gotSchedule != tc.want {
				t.Errorf("schedule.PartSpec.CriticalStep(%q, nilRef=%v) = %q, want %q",
					tc.status, tc.nilRef, gotSchedule, tc.want)
			}
		})
	}
}
