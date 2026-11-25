// Package version provides build-time and runtime version metadata for Invar
// without pulling in external dependencies.
package version

import (
	"encoding/json"
	"fmt"
	"runtime"
)

var (
	gitVersion = "v0.1.0"
	gitCommit  = "dev"
	buildDate  = "unknown"
)

// Info describes the compiled binary metadata.
type Info struct {
	GitVersion string `json:"gitVersion"`
	GitCommit  string `json:"gitCommit"`
	BuildDate  string `json:"buildDate"`
	GoVersion  string `json:"goVersion"`
	Compiler   string `json:"compiler"`
	Platform   string `json:"platform"`
}

// Get returns the structured version Info.
func Get() Info {
	return Info{
		GitVersion: gitVersion,
		GitCommit:  gitCommit,
		BuildDate:  buildDate,
		GoVersion:  runtime.Version(),
		Compiler:   runtime.Compiler,
		Platform:   fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH),
	}
}

// String returns the short semantic version string.
func String() string {
	return gitVersion
}

// JSON returns serialized Info JSON.
func (i Info) JSON() string {
	b, _ := json.Marshal(i)
	return string(b)
}
