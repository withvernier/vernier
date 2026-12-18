package main

import (
	"encoding/json"
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"

	"github.com/alecthomas/kong"
)

var (
	buildVersion = "dev"
	buildCommit  = ""
	buildTime    = ""
)

type buildInfo struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildTime string `json:"build_time"`
	GoVersion string `json:"go_version"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
}

func resolveBuildInfo() buildInfo {
	info := buildInfo{
		Version:   strings.TrimSpace(buildVersion),
		Commit:    strings.TrimSpace(buildCommit),
		BuildTime: strings.TrimSpace(buildTime),
		GoVersion: runtime.Version(),
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
	}
	if info.Version == "" {
		info.Version = "dev"
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		if info.GoVersion == "" {
			info.GoVersion = bi.GoVersion
		}
		var dirty bool
		for _, setting := range bi.Settings {
			switch setting.Key {
			case "vcs.revision":
				if info.Commit == "" && setting.Value != "" {
					if len(setting.Value) > 12 {
						info.Commit = setting.Value[:12]
					} else {
						info.Commit = setting.Value
					}
				}
			case "vcs.time":
				if info.BuildTime == "" {
					info.BuildTime = setting.Value
				}
			case "vcs.modified":
				dirty = setting.Value == "true"
			}
		}
		if dirty && info.Commit != "" && !strings.HasSuffix(info.Commit, "-dirty") {
			info.Commit += "-dirty"
		}
	}
	if info.Commit == "" {
		info.Commit = "unknown"
	}
	if info.BuildTime == "" {
		info.BuildTime = "unknown"
	}
	return info
}

func formatVersionLine(info buildInfo) string {
	return fmt.Sprintf("ctx %s (commit %s, built %s, %s %s/%s)",
		info.Version, info.Commit, info.BuildTime, info.GoVersion, info.OS, info.Arch)
}

type versionFlag bool

func (v versionFlag) BeforeReset(app *kong.Kong) error {
	fmt.Fprintln(app.Stdout, formatVersionLine(resolveBuildInfo()))
	app.Exit(0)
	return nil
}

type VersionCmd struct {
	JSON bool `name:"json" help:"Вывести информацию о версии в формате JSON."`
}

func (c *VersionCmd) Run(env *ctxRunEnv) error {
	info := resolveBuildInfo()
	if c.JSON {
		return json.NewEncoder(env.out).Encode(info)
	}
	_, err := fmt.Fprintln(env.out, formatVersionLine(info))
	return err
}
