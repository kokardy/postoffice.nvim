package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/kokardy/postoffice.nvim/cli/internal/curlgen"
	"github.com/kokardy/postoffice.nvim/cli/internal/httpexec"
	"github.com/kokardy/postoffice.nvim/cli/internal/savedresp"
	"github.com/kokardy/postoffice.nvim/cli/internal/tomlconv"
)

const maxStdinBytes int64 = 16 * 1024 * 1024 // 16 MB

func readLimited(r io.Reader, limit int64, source string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s exceeded maximum size limit (%d bytes)", source, limit)
	}
	return data, nil
}

func readStdinLimited(r io.Reader, limit int64) ([]byte, error) {
	return readLimited(r, limit, "stdin")
}

type cliErrorPayload struct {
	Error cliErrorBody `json:"error"`
}

type cliErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Line    int    `json:"line,omitempty"`
}

type lineError interface {
	error
	Line() int
}

func main() {
	if len(os.Args) < 2 {
		exitErr("INVALID_ARGS", "subcommand is required (convert, run, curl, responses)", 1)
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
	case "responses":
		runResponses(args)
	default:
		exitErr("UNKNOWN_COMMAND", fmt.Sprintf("unknown subcommand: %s", sub), 1)
	}
}

var errFileExists = errors.New("output file already exists")

func runConvert(args []string) {
	if len(args) < 1 {
		exitErr("INVALID_ARGS", "convert subcommand is required (json-to-toml | toml-to-json)", 1)
	}
	mode := args[0]

	switch mode {
	case "json-to-toml":
		fs := flag.NewFlagSet("convert json-to-toml", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		source := fs.String("source", "", "collection.json path")
		if err := fs.Parse(args[1:]); err != nil {
			exitErr("INVALID_ARGS", err.Error(), 1)
		}
		if *source == "" {
			exitErr("INVALID_ARGS", "--source is required", 1)
		}
		out, err := tomlconv.JSONToTOML(*source)
		if err != nil {
			exitErrFrom("CONVERT_ERROR", err, 2)
		}
		fmt.Print(out)
	case "toml-to-json":
		fs := flag.NewFlagSet("convert toml-to-json", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		source := fs.String("source", "", "collection.json path (optional; omit for standalone export)")
		input := fs.String("input", "", "input TOML file path (defaults to stdin)")
		output := fs.String("output", "", "output collection.json path (defaults to stdout)")
		force := fs.Bool("force", false, "overwrite existing output file")
		name := fs.String("name", "", "fallback collection name when omitted in TOML")
		if err := fs.Parse(args[1:]); err != nil {
			exitErr("INVALID_ARGS", err.Error(), 1)
		}

		var tomlBytes []byte
		var err error
		if *input != "" {
			f, openErr := os.Open(*input)
			if openErr != nil {
				exitErr("READ_ERROR", openErr.Error(), 1)
			}
			tomlBytes, err = readLimited(f, maxStdinBytes, "input file")
			_ = f.Close()
		} else {
			tomlBytes, err = readStdinLimited(os.Stdin, maxStdinBytes)
		}
		if err != nil {
			exitErr("READ_ERROR", err.Error(), 1)
		}

		defaultName := resolveCollectionDefaultName(*name, *input, *output, *source)
		out, err := tomlconv.TOMLToJSONWithOptions(string(tomlBytes), tomlconv.ConvertOptions{
			SourcePath:  *source,
			DefaultName: defaultName,
		})
		if err != nil {
			exitErrFrom("CONVERT_ERROR", err, 2)
		}

		if *output == "" {
			if _, err := os.Stdout.Write(out); err != nil {
				exitErr("WRITE_ERROR", err.Error(), 1)
			}
			return
		}
		if err := writeOutputFileAtomic(*output, out, *force); err != nil {
			if errors.Is(err, errFileExists) {
				exitErr("FILE_EXISTS", err.Error(), 1)
			}
			exitErr("WRITE_ERROR", err.Error(), 1)
		}
	default:
		exitErr("UNKNOWN_COMMAND", fmt.Sprintf("unknown convert mode: %s", mode), 1)
	}
}

func resolveCollectionDefaultName(nameFlag, inputPath, outputPath, sourcePath string) string {
	if n := strings.TrimSpace(nameFlag); n != "" {
		return n
	}
	if inputPath != "" {
		base := filepath.Base(inputPath)
		ext := filepath.Ext(base)
		stem := strings.TrimSuffix(base, ext)
		if stem != "" && stem != "." && stem != ".." {
			return stem
		}
	}
	if outputPath != "" {
		base := filepath.Base(outputPath)
		lower := strings.ToLower(base)
		switch {
		case strings.HasSuffix(lower, ".postman_collection.json"):
			if stem := base[:len(base)-len(".postman_collection.json")]; stem != "" && stem != "." && stem != ".." {
				return stem
			}
		case strings.HasSuffix(lower, ".json"):
			if stem := base[:len(base)-len(".json")]; stem != "" && stem != "." && stem != ".." {
				return stem
			}
		default:
			if base != "" && base != "." && base != ".." {
				return base
			}
		}
	}
	if sourcePath == "" {
		return "Untitled Collection"
	}
	return ""
}

func writeOutputFileAtomic(path string, data []byte, force bool) error {
	dir := filepath.Dir(path)
	dirInfo, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("output directory does not exist or is inaccessible: %w", err)
	}
	if !dirInfo.IsDir() {
		return fmt.Errorf("output parent path is not a directory: %s", dir)
	}

	if !force {
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("%w: %s (use --force to overwrite)", errFileExists, path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("failed to inspect output path: %w", err)
		}

		// Stage in a same-directory temp file and publish via hard link so creation is
		// both crash-atomic and guaranteed not to overwrite existing files or follow symlinks.
		tmpFile, err := os.CreateTemp(dir, ".postoffice-*.tmp")
		if err != nil {
			return fmt.Errorf("failed to create temporary file: %w", err)
		}
		tmpPath := tmpFile.Name()
		defer func() {
			_ = os.Remove(tmpPath)
		}()

		if _, err := tmpFile.Write(data); err != nil {
			_ = tmpFile.Close()
			return fmt.Errorf("failed to write temporary file: %w", err)
		}
		if err := tmpFile.Sync(); err != nil {
			_ = tmpFile.Close()
			return fmt.Errorf("failed to sync temporary file: %w", err)
		}
		if err := tmpFile.Close(); err != nil {
			return fmt.Errorf("failed to close temporary file: %w", err)
		}
		if err := os.Link(tmpPath, path); err != nil {
			if os.IsExist(err) {
				return fmt.Errorf("%w: %s (use --force to overwrite)", errFileExists, path)
			}
			return fmt.Errorf("failed to publish output file: %w", err)
		}
		return nil
	}

	targetPath := path
	perm := os.FileMode(0o600)
	preservePerm := false
	if linfo, err := os.Lstat(path); err == nil {
		if linfo.Mode()&os.ModeSymlink != 0 {
			resolved, evalErr := filepath.EvalSymlinks(path)
			if evalErr != nil {
				return fmt.Errorf("failed to resolve symlink output path: %w", evalErr)
			}
			rinfo, statErr := os.Stat(resolved)
			if statErr != nil {
				return fmt.Errorf("failed to stat resolved output path: %w", statErr)
			}
			if !rinfo.Mode().IsRegular() {
				return fmt.Errorf("output path is not a regular file: %s", path)
			}
			targetPath = resolved
			perm = rinfo.Mode().Perm()
			preservePerm = true
		} else if !linfo.Mode().IsRegular() {
			return fmt.Errorf("output path is not a regular file: %s", path)
		} else {
			perm = linfo.Mode().Perm()
			preservePerm = true
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to inspect output path: %w", err)
	}

	tmpDir := filepath.Dir(targetPath)
	tmpFile, err := os.CreateTemp(tmpDir, ".postoffice-*.tmp")
	if err != nil {
		return fmt.Errorf("failed to create temporary file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("failed to write temporary file: %w", err)
	}
	if preservePerm {
		if err := tmpFile.Chmod(perm); err != nil {
			_ = tmpFile.Close()
			return fmt.Errorf("failed to set output file permissions: %w", err)
		}
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("failed to sync temporary file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("failed to close temporary file: %w", err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("failed to rename temporary file: %w", err)
	}
	cleanup = false
	return nil
}

func runExec(args []string) {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	index := fs.Int("index", -1, "request index (0-based)")
	envPath := fs.String("env", "", "environment.json path")
	globalsPath := fs.String("globals", "", "globals.json path")
	sourcePath := fs.String("source", "", "source collection.json path")
	stateDir := fs.String("state-dir", "", "local state persistence directory")
	baseDir := fs.String("base-dir", "", "base directory for relative paths")
	timeoutMS := fs.Int("timeout", 30000, "timeout in milliseconds")
	maxRedirects := fs.Int("max-redirects", 10, "maximum HTTP redirects allowed (<=0 disables redirects, max 50)")
	insecure := fs.Bool("insecure", false, "skip TLS verification")
	allowCollectionInsecure := fs.Bool("allow-collection-insecure", false, "allow collection strict_ssl=false to skip TLS verification")
	allowExternalFiles := fs.Bool("allow-external-files", false, "allow file/formdata references outside base-dir")
	disableScripts := fs.Bool("disable-scripts", false, "disable prerequest and test script execution")
	maxInlineBodyBytes := fs.Int("max-inline-body-bytes", 262144, "max inline response body size in bytes (<=0 disables limit)")
	maxResponseBodyBytes := fs.Int64("max-response-bytes", 52428800, "max total response body size in bytes (<=0 uses default 50MB)")
	responseBodyDir := fs.String("response-body-dir", "", "directory to write large or binary response bodies")
	responseBodyCleanup := fs.Bool("response-body-cleanup", false, "enable automatic cleanup of old response body files in response-body-dir")
	responseBodyMaxAgeDays := fs.Int("response-body-max-age-days", 7, "max age in days for cached response body files (<=0 disables age limit)")
	responseBodyMaxFiles := fs.Int("response-body-max-files", 100, "max number of cached response body files (<=0 disables count limit)")
	responseBodyExtraExtensions := fs.String("response-body-extra-extensions", "", "comma-separated additional allowed response file extensions")
	if err := fs.Parse(args); err != nil {
		exitErr("INVALID_ARGS", err.Error(), 1)
	}
	if *index < 0 {
		exitErr("INVALID_ARGS", "--index must be >= 0", 1)
	}

	stdinBytes, err := readStdinLimited(os.Stdin, maxStdinBytes)
	if err != nil {
		exitErr("READ_ERROR", err.Error(), 1)
	}

	optMaxInline := *maxInlineBodyBytes
	if optMaxInline <= 0 {
		optMaxInline = -1
	}

	optMaxResponse := *maxResponseBodyBytes
	if optMaxResponse <= 0 {
		optMaxResponse = 0
	}

	optMaxAgeDays := *responseBodyMaxAgeDays
	if optMaxAgeDays <= 0 {
		optMaxAgeDays = -1
	}
	optMaxFiles := *responseBodyMaxFiles
	if optMaxFiles <= 0 {
		optMaxFiles = -1
	}
	var extraExts []string
	if strings.TrimSpace(*responseBodyExtraExtensions) != "" {
		for _, part := range strings.Split(*responseBodyExtraExtensions, ",") {
			if p := strings.TrimSpace(part); p != "" {
				extraExts = append(extraExts, p)
			}
		}
	}

	optMaxRedirects := *maxRedirects
	if optMaxRedirects <= 0 {
		optMaxRedirects = -1
	}

	res, err := httpexec.Execute(string(stdinBytes), httpexec.Options{
		Index:                       *index,
		EnvPath:                     *envPath,
		GlobalsPath:                 *globalsPath,
		SourcePath:                  *sourcePath,
		StateDir:                    *stateDir,
		BaseDir:                     *baseDir,
		TimeoutMS:                   *timeoutMS,
		MaxRedirects:                optMaxRedirects,
		Insecure:                    *insecure,
		AllowCollectionInsecure:     *allowCollectionInsecure,
		AllowExternalFiles:          *allowExternalFiles,
		DisableScripts:              *disableScripts,
		MaxInlineBodyBytes:          optMaxInline,
		MaxResponseBodyBytes:        optMaxResponse,
		ResponseBodyDir:             *responseBodyDir,
		ResponseBodyCleanup:         *responseBodyCleanup,
		ResponseBodyMaxAgeDays:      optMaxAgeDays,
		ResponseBodyMaxFiles:        optMaxFiles,
		ResponseBodyExtraExtensions: extraExts,
	})
	if err != nil {
		exitErrFrom("EXEC_ERROR", err, 2)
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
	sourcePath := fs.String("source", "", "source collection.json path")
	stateDir := fs.String("state-dir", "", "local state persistence directory")
	baseDir := fs.String("base-dir", "", "base directory for relative paths")
	insecure := fs.Bool("insecure", false, "skip TLS verification")
	allowCollectionInsecure := fs.Bool("allow-collection-insecure", false, "allow collection strict_ssl=false to skip TLS verification")
	allowExternalFiles := fs.Bool("allow-external-files", false, "allow file/formdata references outside base-dir")
	allowSideEffects := fs.Bool("allow-side-effects", false, "allow prerequest scripts and OAuth2 network fetches during curl generation")
	shell := fs.String("shell", "auto", "target shell for quoting (auto|posix|powershell)")
	maskSecrets := fs.Bool("mask-secrets", false, "mask secret values")
	if err := fs.Parse(args); err != nil {
		exitErr("INVALID_ARGS", err.Error(), 1)
	}
	if *index < 0 {
		exitErr("INVALID_ARGS", "--index must be >= 0", 1)
	}

	stdinBytes, err := readStdinLimited(os.Stdin, maxStdinBytes)
	if err != nil {
		exitErr("READ_ERROR", err.Error(), 1)
	}

	cmd, err := curlgen.Generate(string(stdinBytes), httpexec.Options{
		Index:                   *index,
		EnvPath:                 *envPath,
		GlobalsPath:             *globalsPath,
		SourcePath:              *sourcePath,
		StateDir:                *stateDir,
		BaseDir:                 *baseDir,
		Insecure:                *insecure,
		AllowCollectionInsecure: *allowCollectionInsecure,
		AllowExternalFiles:      *allowExternalFiles,
		AllowCurlSideEffects:    *allowSideEffects,
		CurlShell:               *shell,
	}, *maskSecrets)
	if err != nil {
		exitErrFrom("CURL_ERROR", err, 2)
	}

	fmt.Print(cmd)
}

func runResponses(args []string) {
	if len(args) < 1 {
		exitErr("INVALID_ARGS", "responses subcommand is required (list | save)", 1)
	}
	mode := args[0]
	if mode != "list" && mode != "save" {
		exitErr("UNKNOWN_COMMAND", fmt.Sprintf("unknown responses mode: %s", mode), 1)
	}
	fs := flag.NewFlagSet("responses "+mode, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	source := fs.String("source", "", "collection.json path")
	id := fs.String("id", "", "request item id")
	index := fs.Int("index", -1, "request index (0-based)")
	var name *string
	if mode == "save" {
		name = fs.String("name", "", "saved response name")
	}

	if err := fs.Parse(args[1:]); err != nil {
		exitErr("INVALID_ARGS", err.Error(), 1)
	}
	if *source == "" {
		exitErr("INVALID_ARGS", "--source is required", 1)
	}
	if *id == "" && *index < 0 {
		exitErr("INVALID_ARGS", "--id or --index >= 0 is required", 1)
	}

	switch mode {
	case "list":
		items, err := savedresp.List(*source, *index, *id)
		if err != nil {
			exitErrFrom("RESPONSES_ERROR", err, 2)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(items); err != nil {
			exitErr("ENCODE_ERROR", err.Error(), 1)
		}
	case "save":
		stdinBytes, err := readStdinLimited(os.Stdin, maxStdinBytes)
		if err != nil {
			exitErr("READ_ERROR", err.Error(), 1)
		}
		var input *savedresp.SaveInput
		if err := json.Unmarshal(stdinBytes, &input); err != nil || input == nil {
			msg := "failed to parse save payload JSON: null or invalid JSON object"
			if err != nil {
				msg = fmt.Sprintf("failed to parse save payload JSON: %v", err)
			}
			exitErr("INVALID_ARGS", msg, 1)
		}
		if name != nil && *name != "" {
			input.Name = *name
		}
		saved, err := savedresp.Save(*source, *index, *id, *input)
		if err != nil {
			exitErrFrom("RESPONSES_ERROR", err, 2)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(saved); err != nil {
			exitErr("ENCODE_ERROR", err.Error(), 1)
		}
	}
}

func extractErrorLine(err error) int {
	var le lineError
	if errors.As(err, &le) {
		if line := le.Line(); line > 0 {
			return line
		}
	}
	return 0
}

func exitErr(code, msg string, exitCode int) {
	exitErrWithLine(code, msg, 0, exitCode)
}

func exitErrFrom(code string, err error, exitCode int) {
	exitErrWithLine(code, err.Error(), extractErrorLine(err), exitCode)
}

func exitErrWithLine(code, msg string, line, exitCode int) {
	payload := cliErrorPayload{
		Error: cliErrorBody{
			Code:    code,
			Message: msg,
			Line:    line,
		},
	}
	b, _ := json.Marshal(payload)
	fmt.Fprintln(os.Stderr, string(b))
	os.Exit(exitCode)
}
