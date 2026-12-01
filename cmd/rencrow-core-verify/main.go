package main

import (
	"context"
	"os"

	"github.com/Nyukimin/RenCrow_CORE/internal/buildinfo"
)

func main() {
	if buildInfoHandled, buildInfoExitCode := buildinfo.HandleBuildInfoFlag(os.Args[1:], os.Stdout, os.Stderr); buildInfoHandled {
		os.Exit(buildInfoExitCode)
	}

	os.Exit(runVerifierCLI(context.Background(), os.Args[1:], os.Stdout, os.Stderr, verifierDependencies{}))
}
