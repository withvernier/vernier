package factsheet

import "testing"

func TestCheckTestCountClaims_DeduplicatesRepeatedOutcomes(t *testing.T) {
	t.Parallel()

	repeated := []EvalOutcomeInput{
		{Command: "go test ./pkg/a", Packages: []string{"example.com/app/pkg/a"}, Passed: true, TestsRun: 5, TestsPassed: 5},
		{Command: "go  test  ./pkg/a", Packages: []string{"example.com/app/pkg/a"}, Passed: true, TestsRun: 5, TestsPassed: 5},
	}
	if got := checkTestCountClaims("All good: 5 tests passed.", repeated); len(got) != 0 {
		t.Fatalf("exact count after dedup should not warn, got %+v", got)
	}
	mismatches := checkTestCountClaims("All good: 10 tests passed.", repeated)
	if len(mismatches) != 1 || mismatches[0].Kind != "test_count_mismatch" {
		t.Fatalf("expected test_count_mismatch when claiming inflated duplicate count, got %+v", mismatches)
	}

	distinct := []EvalOutcomeInput{
		{Command: "go test ./pkg/a -run TestOne", Packages: []string{"example.com/app/pkg/a"}, Passed: true, TestsRun: 3, TestsPassed: 3},
		{Command: "go test ./pkg/a -run TestTwo", Packages: []string{"example.com/app/pkg/a"}, Passed: true, TestsRun: 4, TestsPassed: 4},
	}
	if got := checkTestCountClaims("Verified: 7 tests passed.", distinct); len(got) != 0 {
		t.Fatalf("distinct test runs must still accumulate, got %+v", got)
	}
}
