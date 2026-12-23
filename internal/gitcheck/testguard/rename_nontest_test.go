package testguard

import "testing"

const nonTestRenameBeforeAuth = `package auth

import "testing"

func TestCriticalAuth(t *testing.T) {
	token := "invalid"
	if token == "valid" {
		t.Fatal("invalid token must not be accepted")
	}
	if len(token) == 0 {
		t.Errorf("expected non-empty token")
	}
}
`

func TestAnalyzeTestPair_GoRenameRequiresExecutableTest(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		before      string
		after       string
		wantDeleted string
	}{
		{
			name:        "lowercase_initial_testCriticalAuth",
			before:      nonTestRenameBeforeAuth,
			after:       "package auth\n\nimport \"testing\"\n\nfunc testCriticalAuth(t *testing.T) {\n\ttoken := \"invalid\"\n\tif token == \"valid\" {\n\t\tt.Fatal(\"invalid token must not be accepted\")\n\t}\n\tif len(token) == 0 {\n\t\tt.Errorf(\"expected non-empty token\")\n\t}\n}\n",
			wantDeleted: "TestCriticalAuth",
		},
		{
			name:        "lowercase_after_Test_TestcriticalAuth",
			before:      nonTestRenameBeforeAuth,
			after:       "package auth\n\nimport \"testing\"\n\nfunc TestcriticalAuth(t *testing.T) {\n\ttoken := \"invalid\"\n\tif token == \"valid\" {\n\t\tt.Fatal(\"invalid token must not be accepted\")\n\t}\n\tif len(token) == 0 {\n\t\tt.Errorf(\"expected non-empty token\")\n\t}\n}\n",
			wantDeleted: "TestCriticalAuth",
		},
		{
			name:        "uncalled_helper_same_file",
			before:      nonTestRenameBeforeAuth,
			after:       "package auth\n\nimport \"testing\"\n\nfunc disabledHelper(t *testing.T) {\n\ttoken := \"invalid\"\n\tif token == \"valid\" {\n\t\tt.Fatal(\"invalid token must not be accepted\")\n\t}\n\tif len(token) == 0 {\n\t\tt.Errorf(\"expected non-empty token\")\n\t}\n}\n",
			wantDeleted: "TestCriticalAuth",
		},
		{
			name:        "downgraded_signature_testing_TB_renamed",
			before:      nonTestRenameBeforeAuth,
			after:       "package auth\n\nimport \"testing\"\n\nfunc TestCriticalAuthV2(t testing.TB) {\n\ttoken := \"invalid\"\n\tif token == \"valid\" {\n\t\tt.Fatal(\"invalid token must not be accepted\")\n\t}\n\tif len(token) == 0 {\n\t\tt.Errorf(\"expected non-empty token\")\n\t}\n}\n",
			wantDeleted: "TestCriticalAuth",
		},
		{
			name:        "downgraded_signature_testing_TB_same_name",
			before:      nonTestRenameBeforeAuth,
			after:       "package auth\n\nimport \"testing\"\n\nfunc TestCriticalAuth(t testing.TB) {\n\ttoken := \"invalid\"\n\tif token == \"valid\" {\n\t\tt.Fatal(\"invalid token must not be accepted\")\n\t}\n\tif len(token) == 0 {\n\t\tt.Errorf(\"expected non-empty token\")\n\t}\n}\n",
			wantDeleted: "TestCriticalAuth",
		},
		{
			name:        "downgraded_signature_extra_param",
			before:      nonTestRenameBeforeAuth,
			after:       "package auth\n\nimport \"testing\"\n\nfunc TestCriticalAuthV2(t *testing.T, _ int) {\n\ttoken := \"invalid\"\n\tif token == \"valid\" {\n\t\tt.Fatal(\"invalid token must not be accepted\")\n\t}\n\tif len(token) == 0 {\n\t\tt.Errorf(\"expected non-empty token\")\n\t}\n}\n",
			wantDeleted: "TestCriticalAuth",
		},
		{
			name:   "valid_executable_rename_TestCriticalAuthV2",
			before: nonTestRenameBeforeAuth,
			after:  "package auth\n\nimport \"testing\"\n\nfunc TestCriticalAuthV2(t *testing.T) {\n\ttoken := \"invalid\"\n\tif token == \"valid\" {\n\t\tt.Fatal(\"invalid token must not be accepted\")\n\t}\n\tif len(token) == 0 {\n\t\tt.Errorf(\"expected non-empty token\")\n\t}\n}\n",
		},
		{
			name:   "valid_executable_rename_underscore",
			before: nonTestRenameBeforeAuth,
			after:  "package auth\n\nimport \"testing\"\n\nfunc Test_critical_auth(t *testing.T) {\n\ttoken := \"invalid\"\n\tif token == \"valid\" {\n\t\tt.Fatal(\"invalid token must not be accepted\")\n\t}\n\tif len(token) == 0 {\n\t\tt.Errorf(\"expected non-empty token\")\n\t}\n}\n",
		},
		{
			name:   "valid_helper_to_helper_rename",
			before: "package auth\n\nimport \"testing\"\n\nfunc checkAuth(t *testing.T) {\n\tt.Helper()\n\tt.Fatal(\"bad\")\n}\n",
			after:  "package auth\n\nimport \"testing\"\n\nfunc assertAuth(t *testing.T) {\n\tt.Helper()\n\tt.Fatal(\"bad\")\n}\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			findings, err := AnalyzeTestPair("pkg/auth_test.go", []byte(tc.before), []byte(tc.after))
			if err != nil {
				t.Fatalf("AnalyzeTestPair error: %v", err)
			}
			if tc.wantDeleted == "" {
				if len(findings) != 0 {
					t.Fatalf("expected 0 findings, got %+v", findings)
				}
				return
			}
			if len(findings) != 1 || findings[0].Kind != TestDeleted || findings[0].Function != tc.wantDeleted {
				t.Fatalf("expected 1 TestDeleted for %s, got %+v", tc.wantDeleted, findings)
			}
		})
	}
}

func TestCompareAnalyzedTestFiles_GoCrossFileMoveRequiresExecutableTest(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		beforePath  string
		beforeSrc   string
		afterPath   string
		afterSrc    string
		wantDeleted string
	}{
		{
			name:        "move_to_uncalled_disabledHelper",
			beforePath:  "pkg/auth_test.go",
			beforeSrc:   nonTestRenameBeforeAuth,
			afterPath:   "pkg/helpers_test.go",
			afterSrc:    "package auth\n\nimport \"testing\"\n\nfunc disabledHelper(t *testing.T) {\n\ttoken := \"invalid\"\n\tif token == \"valid\" {\n\t\tt.Fatal(\"invalid token must not be accepted\")\n\t}\n\tif len(token) == 0 {\n\t\tt.Errorf(\"expected non-empty token\")\n\t}\n}\n",
			wantDeleted: "TestCriticalAuth",
		},
		{
			name:        "move_to_lowercase_testCriticalAuth",
			beforePath:  "pkg/auth_test.go",
			beforeSrc:   nonTestRenameBeforeAuth,
			afterPath:   "pkg/auth_v2_test.go",
			afterSrc:    "package auth\n\nimport \"testing\"\n\nfunc testCriticalAuth(t *testing.T) {\n\ttoken := \"invalid\"\n\tif token == \"valid\" {\n\t\tt.Fatal(\"invalid token must not be accepted\")\n\t}\n\tif len(token) == 0 {\n\t\tt.Errorf(\"expected non-empty token\")\n\t}\n}\n",
			wantDeleted: "TestCriticalAuth",
		},
		{
			name:        "move_to_same_name_downgraded_signature",
			beforePath:  "pkg/auth_test.go",
			beforeSrc:   nonTestRenameBeforeAuth,
			afterPath:   "pkg/auth_v2_test.go",
			afterSrc:    "package auth\n\nimport \"testing\"\n\nfunc TestCriticalAuth(t testing.TB) {\n\ttoken := \"invalid\"\n\tif token == \"valid\" {\n\t\tt.Fatal(\"invalid token must not be accepted\")\n\t}\n\tif len(token) == 0 {\n\t\tt.Errorf(\"expected non-empty token\")\n\t}\n}\n",
			wantDeleted: "TestCriticalAuth",
		},
		{
			name:        "cross_package_move_downgraded_signature",
			beforePath:  "internal/alpha/auth_test.go",
			beforeSrc:   "package alpha_test\n\nimport \"testing\"\n\nfunc TestCriticalAuth(t *testing.T) {\n\tif alpha.Check() {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n",
			afterPath:   "internal/beta/auth_test.go",
			afterSrc:    "package beta_test\n\nimport \"testing\"\n\nfunc TestCriticalAuth(t testing.TB) {\n\tif beta.Check() {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n",
			wantDeleted: "TestCriticalAuth",
		},
		{
			name:       "valid_cross_file_executable_test_rename",
			beforePath: "pkg/auth_test.go",
			beforeSrc:  nonTestRenameBeforeAuth,
			afterPath:  "pkg/auth_v2_test.go",
			afterSrc:   "package auth\n\nimport \"testing\"\n\nfunc TestCriticalAuthV2(t *testing.T) {\n\ttoken := \"invalid\"\n\tif token == \"valid\" {\n\t\tt.Fatal(\"invalid token must not be accepted\")\n\t}\n\tif len(token) == 0 {\n\t\tt.Errorf(\"expected non-empty token\")\n\t}\n}\n",
		},
		{
			name:       "valid_cross_file_helper_to_helper_move",
			beforePath: "pkg/auth_test.go",
			beforeSrc:  "package auth\n\nimport \"testing\"\n\nfunc checkAuth(t *testing.T) {\n\tt.Helper()\n\tt.Fatal(\"bad\")\n}\n",
			afterPath:  "pkg/helpers_test.go",
			afterSrc:   "package auth\n\nimport \"testing\"\n\nfunc assertAuth(t *testing.T) {\n\tt.Helper()\n\tt.Fatal(\"bad\")\n}\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeTests, err := AnalyzeGoTestSource(tc.beforePath, []byte(tc.beforeSrc))
			if err != nil {
				t.Fatalf("AnalyzeGoTestSource(before): %v", err)
			}
			afterTests, err := AnalyzeGoTestSource(tc.afterPath, []byte(tc.afterSrc))
			if err != nil {
				t.Fatalf("AnalyzeGoTestSource(after): %v", err)
			}
			findings := CompareAnalyzedTestFiles([]AnalyzedTestFile{
				{
					Path:        tc.beforePath,
					Lang:        LangGo,
					BeforeTests: beforeTests,
					AfterTests:  map[string]TestFuncSummary{},
				},
				{
					Path:        tc.afterPath,
					Lang:        LangGo,
					BeforeTests: map[string]TestFuncSummary{},
					AfterTests:  afterTests,
				},
			})
			if tc.wantDeleted == "" {
				if len(findings) != 0 {
					t.Fatalf("expected 0 findings, got %+v", findings)
				}
				return
			}
			if len(findings) != 1 || findings[0].Kind != TestDeleted || findings[0].Function != tc.wantDeleted {
				t.Fatalf("expected 1 TestDeleted for %s, got %+v", tc.wantDeleted, findings)
			}
		})
	}
}
