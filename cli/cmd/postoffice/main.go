package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/kokardy/postoffice.nvim/cli/internal/curlgen"
	"github.com/kokardy/postoffice.nvim/cli/internal/httpexec"
	"github.com/kokardy/postoffice.nvim/cli/internal/tomlconv"
)

type cliErrorPayload struct {
	Error cliErrorBody `json:"error"`
}

type cliErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func main() {
	if len(os.Args) < 2 {
		exitErr("INVALID_ARGS", "サブコマンドを指定してください (convert, run, curl)", 1)
	}

	sub := os.Args[1]
	args := os.Args[2:]

	switch sub {
	case "convert":
		runConvert(args)
	case "run":
		runExec(args)
	case "curl":
		runCurl(args)
	default:
		exitErr("UNKNOWN_COMMAND", fmt.Sprintf("未知のサブコマンドです: %s", sub), 1)
	}
}

func runConvert(args []string) {
	if len(args) < 1 {
		exitErr("INVALID_ARGS", "convert のサブコマンド (json-to-toml | toml-to-json) を指定してください", 1)
	}
	mode := args[0]
	fs := flag.NewFlagSet("convert "+mode, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	source := fs.String("source", "", "collection.json path")
	if err := fs.Parse(args[1:]); err != nil {
		exitErr("INVALID_ARGS", err.Error(), 1)
	}
	if *source == "" {
		exitErr("INVALID_ARGS", "--source は必須です", 1)
	}

	switch mode {
	case "json-to-toml":
		out, err := tomlconv.JSONToTOML(*source)
		if err != nil {
			exitErr("CONVERT_ERROR", err.Error(), 2)
		}
		fmt.Print(out)
	case "toml-to-json":
		stdinBytes, err := io.ReadAll(os.Stdin)
		if err != nil {
			exitErr("READ_ERROR", err.Error(), 1)
		}
		out, err := tomlconv.TOMLToJSON(string(stdinBytes), *source)
		if err != nil {
			exitErr("CONVERT_ERROR", err.Error(), 2)
		}
		os.Stdout.Write(out)
	default:
		exitErr("UNKNOWN_COMMAND", fmt.Sprintf("未知の convert モードです: %s", mode), 1)
	}
}

func runExec(args []string) {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	index := fs.Int("index", -1, "request index (0-based)")
	envPath := fs.String("env", "", "environment.json path")
	globalsPath := fs.String("globals", "", "globals.json path")
	baseDir := fs.String("base-dir", "", "base directory for relative paths")
	timeoutMS := fs.Int("timeout", 30000, "timeout in milliseconds")
	insecure := fs.Bool("insecure", false, "skip TLS verification")
	if err := fs.Parse(args); err != nil {
		exitErr("INVALID_ARGS", err.Error(), 1)
	}
	if *index < 0 {
		exitErr("INVALID_ARGS", "--index は 0 以上を指定してください", 1)
	}

	stdinBytes, err := io.ReadAll(os.Stdin)
	if err != nil {
		exitErr("READ_ERROR", err.Error(), 1)
	}

	res, err := httpexec.Execute(string(stdinBytes), httpexec.Options{
		Index:       *index,
		EnvPath:     *envPath,
		GlobalsPath: *globalsPath,
		BaseDir:     *baseDir,
		TimeoutMS:   *timeoutMS,
		Insecure:    *insecure,
	})
	if err != nil {
		exitErr("EXEC_ERROR", err.Error(), 2)
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(res); err != nil {
		exitErr("ENCODE_ERROR", err.Error(), 1)
	}
}

func runCurl(args []string) {
	fs := flag.NewFlagSet("curl", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	index := fs.Int("index", -1, "request index (0-based)")
	envPath := fs.String("env", "", "environment.json path")
	globalsPath := fs.String("globals", "", "globals.json path")
	baseDir := fs.String("base-dir", "", "base directory for relative paths")
	insecure := fs.Bool("insecure", false, "skip TLS verification")
	maskSecrets := fs.Bool("mask-secrets", false, "mask secret values")
	if err := fs.Parse(args); err != nil {
		exitErr("INVALID_ARGS", err.Error(), 1)
	}
	if *index < 0 {
		exitErr("INVALID_ARGS", "--index は 0 以上を指定してください", 1)
	}

	stdinBytes, err := io.ReadAll(os.Stdin)
	if err != nil {
		exitErr("READ_ERROR", err.Error(), 1)
	}

	cmd, err := curlgen.Generate(string(stdinBytes), httpexec.Options{
		Index:       *index,
		EnvPath:     *envPath,
		GlobalsPath: *globalsPath,
		BaseDir:     *baseDir,
		Insecure:    *insecure,
	}, *maskSecrets)
	if err != nil {
		exitErr("CURL_ERROR", err.Error(), 2)
	}

	fmt.Print(cmd)
}

func exitErr(code, msg string, exitCode int) {
	payload := cliErrorPayload{
		Error: cliErrorBody{
			Code:    code,
			Message: msg,
		},
	}
	b, _ := json.Marshal(payload)
	fmt.Fprintln(os.Stderr, string(b))
	os.Exit(exitCode)
}
