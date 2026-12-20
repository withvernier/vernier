package gitcheck

import "vernier/internal/gitcheck/testguard"

type testLang = testguard.FileLang

const (
	langNone   = testguard.LangNone
	langGo     = testguard.LangGo
	langTS     = testguard.LangTS
	langTSX    = testguard.LangTSX
	langJS     = testguard.LangJS
	langPython = testguard.LangPython
	langJava   = testguard.LangJava
	langSwift  = testguard.LangSwift
)

var (
	classifyTestFile    = testguard.ClassifyTestFile
	analyzeGoTestSource = testguard.AnalyzeGoTestSource
)

type testFuncSummary = testguard.TestFuncSummary

type analyzedTestFile struct {
	path        string
	lang        testLang
	beforeTests map[string]testFuncSummary
	afterTests  map[string]testFuncSummary
}

func compareAnalyzedTestFiles(files []analyzedTestFile) []TestWeakeningFinding {
	converted := make([]testguard.AnalyzedTestFile, len(files))
	for i, f := range files {
		converted[i] = testguard.AnalyzedTestFile{
			Path:        f.path,
			Lang:        f.lang,
			BeforeTests: f.beforeTests,
			AfterTests:  f.afterTests,
		}
	}
	return testguard.CompareAnalyzedTestFiles(converted)
}
