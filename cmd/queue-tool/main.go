package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/Dunky13/agent-job-queue/internal/tooling"
)

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("Expected tokens, check-source, check-commits, render-manifest, verify-app, or verify-build-artifact")
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	switch args[0] {
	case "verify-build-artifact":
		archive := flags.String("archive", "", "original GitHub artifact ZIP")
		digest := flags.String("digest", "", "GitHub artifact SHA-256 digest")
		commit := flags.String("commit", "", "original source commit")
		build := flags.Int("build", 0, "original build number")
		output := flags.String("output", "", "new verified artifact directory")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		version, err := tooling.VerifyBuildArtifact(*archive, *digest, *commit, *build, *output)
		if err == nil {
			fmt.Println(version)
		}
		return err
	case "shift-fixture":
		input := flags.String("input", "", "public fixture input")
		output := flags.String("output", "", "rebased output")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		return tooling.ShiftFixture(*input, *output)
	case "verify-app":
		app := flags.String("app", "", "extracted Agent Queue.app")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		return tooling.VerifyApp(*app)
	case "licenses":
		output := flags.String("output", "", "license output directory")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *output == "" {
			return errors.New("Output directory is required")
		}
		return tooling.WriteLicenses(*output)
	case "tokens":
		root := flags.String("root", ".", "repository root")
		check := flags.Bool("check", false, "fail when a generated file differs from the committed one")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		return tooling.Tokens(*root, *check)
	case "check-source":
		root := flags.String("root", ".", "repository root")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		return tooling.CheckSource(*root)
	case "check-commits":
		base := flags.String("base", "", "base revision")
		head := flags.String("head", "HEAD", "head revision")
		local := flags.Bool("verify-local", false, "verify Git signatures")
		repo := flags.String("github-repository", "", "GitHub signature verification repository")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		return tooling.CheckCommits(*base, *head, *local, *repo)
	case "render-manifest":
		archive := flags.String("archive", "", "app ZIP")
		version := flags.String("version", "", "version")
		tag := flags.String("tag", "", "immutable tag")
		commit := flags.String("commit", "", "commit")
		build := flags.Int("build", 0, "build number")
		output := flags.String("output", "", "output directory")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *output == "" {
			return errors.New("Output directory is required")
		}
		return tooling.RenderRelease(*archive, *version, *tag, *commit, *build, *output)
	}
	return fmt.Errorf("Unknown tool %q", args[0])
}
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
