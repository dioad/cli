package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/dioad/config/configcheck"
)

// ReferenceChecker is implemented by a config that refers to other things it
// can only be fully checked against, such as plugin manifests or files it
// names. ValidateConfigFile and CheckConfigFile call CheckReferences after
// Validate.
type ReferenceChecker interface {
	// CheckReferences adds problems with the config itself that need its
	// references to find, such as an entry whose type nothing provides, to
	// findings. It returns problems inside a referenced file as a
	// *FileError, joined with errors.Join if there are several.
	CheckReferences(findings *configcheck.Collector) error
}

// FileError is a problem inside a file a config refers to, reported under
// that file's path.
type FileError struct {
	Path string
	Err  error
}

// Error returns the file's path followed by its problems.
func (e *FileError) Error() string {
	return e.Path + ":\n" + e.Err.Error()
}

// Unwrap returns the problems inside the file.
func (e *FileError) Unwrap() error {
	return e.Err
}

// ValidateConfigFileOpt is a functional option for ValidateConfigFile and
// CheckConfigFile.
type ValidateConfigFileOpt func(*validateConfigFileOptions)

type validateConfigFileOptions struct {
	envPrefix   string
	presets     *PresetSet
	presetNames []string
	presetExtra []string

	skipReferences bool
}

// WithConfigFilePresets makes ValidateConfigFile check the configuration the
// service would build with the named presets applied to the file, as InitConfig
// does. names are those asked for explicitly; with none, the file's own preset
// list is used. extra are applied after them either way, as the shorthand flags
// are.
func WithConfigFilePresets(set *PresetSet, names []string, extra ...string) ValidateConfigFileOpt {
	return func(o *validateConfigFileOptions) {
		o.presets = set
		o.presetNames = names
		o.presetExtra = extra
	}
}

// WithEnvOverrides makes ValidateConfigFile apply the environment variables
// that override the file's settings when InitConfig loads it for appName, so
// the result is for the configuration the service would start with here and
// not for the file alone.
//
// As in InitConfig, a variable sets a setting whether or not the file lists it,
// except a map or a list of blocks, and an empty variable overrides nothing. A
// variable that matches no setting is not a problem: the environment is shared with everything else on the machine.
func WithEnvOverrides(appName string) ValidateConfigFileOpt {
	return func(o *validateConfigFileOptions) { o.envPrefix = appName }
}

// WithoutReferenceChecks checks the config file by itself: CheckReferences is
// not called, so the files and other things it refers to are not loaded.
func WithoutReferenceChecks() ValidateConfigFileOpt {
	return func(o *validateConfigFileOptions) { o.skipReferences = true }
}

// mode says whether the environment was applied, for the result line.
func (o validateConfigFileOptions) mode() string {
	if o.envPrefix == "" {
		return "environment overrides not applied"
	}

	return "environment overrides applied"
}

// ValidateConfigFile checks the config file at path as the service would at
// startup, without starting it, and writes the result to w: every problem, one
// per line under the path of the file it is in, or a line saying the file is
// valid. The file is decoded strictly into cfg, so a key that matches no field
// is a problem, and cfg's Validate method is then called, so a setting it
// rejects is too. If cfg is a ReferenceChecker, what it refers to is checked
// as well. All are reported together. It returns an error if the file is
// invalid or cannot be read.
//
// If cfg is a KeyRenamer, an old name of a renamed key is written as a warning,
// which is not a problem and does not make the file invalid.
//
// Only the file is checked unless WithEnvOverrides is given. The result line
// and the returned error say which.
func ValidateConfigFile(w io.Writer, path string, cfg Validator, opts ...ValidateConfigFileOpt) error {
	options := newValidateConfigFileOptions(opts)

	warnings, findings, referenceErr, err := checkConfig(path, cfg, options)
	if err != nil {
		return err
	}

	report := newValidationReport(path, findings.Findings(), referenceErr)
	if report.problems == 0 {
		_, err = fmt.Fprintf(w, "%s is valid (%s)\n%s", path, options.mode(), warningText(warnings))

		return err
	}

	if _, err = io.WriteString(w, report.text+warningText(warnings)); err != nil {
		return err
	}

	return fmt.Errorf("%s: %d configuration problem(s) found (%s)", path, report.problems, options.mode())
}

// CheckConfigFile checks the config file at path as ValidateConfigFile does,
// and returns the problems as errors in place of writing a report: the file is
// decoded strictly into cfg, cfg's Validate method is called and, if cfg is a
// ReferenceChecker, its CheckReferences method. It returns nil if there is no
// problem.
//
// Every problem is returned together, joined with errors.Join: first those of
// the config itself, as one *configcheck.Error, then a *FileError for each
// problem in a file the config refers to. Either part may be absent. An error
// that is neither means the config could not be checked, for example because
// the file could not be read.
//
// Because a *FileError may itself wrap a *configcheck.Error, errors.As finds
// that one when the config itself has no problem. To tell them apart, range
// over the joined errors (Unwrap() []error) and test each one's type.
//
// An old name of a renamed key is not a problem, so it is not returned.
func CheckConfigFile(path string, cfg Validator, opts ...ValidateConfigFileOpt) error {
	_, findings, referenceErr, err := checkConfig(path, cfg, newValidateConfigFileOptions(opts))
	if err != nil {
		return err
	}

	var fileErrs []error
	for _, leaf := range errorLeaves(referenceErr) {
		if fileErr, ok := errors.AsType[*FileError](leaf); ok {
			fileErrs = append(fileErrs, fileErr)

			continue
		}
		findings.Add(leaf)
	}

	return errors.Join(append([]error{findings.Err()}, fileErrs...)...)
}

func newValidateConfigFileOptions(opts []ValidateConfigFileOpt) validateConfigFileOptions {
	var options validateConfigFileOptions
	for _, opt := range opts {
		opt(&options)
	}

	return options
}

// warningText lays out warnings as "config validate" prints them after its
// result.
func warningText(warnings []configcheck.Finding) string {
	if len(warnings) == 0 {
		return ""
	}

	var text strings.Builder
	text.WriteString("Deprecated settings, which still work:\n")
	for _, w := range warnings {
		text.WriteString("  " + w.String() + "\n")
	}

	return text.String()
}

// checkConfig is the check ValidateConfigFile and CheckConfigFile share. It
// returns a warning for each old name of a renamed key, the findings of the decode and of Validate and CheckReferences, and
// the error CheckReferences returned. err means the file could not be checked.
func checkConfig(path string, cfg Validator, options validateConfigFileOptions) (warnings []configcheck.Finding, findings *configcheck.Collector, referenceErr, err error) {
	warnings, err = decodeConfigFile(path, cfg, options)
	if _, isFindings := errors.AsType[*configcheck.Error](err); err != nil && !isFindings {
		return nil, nil, nil, err
	}

	findings = configcheck.NewCollector()
	findings.Add(err)
	findings.Add(cfg.Validate())

	if rc, ok := cfg.(ReferenceChecker); ok && !options.skipReferences {
		referenceErr = rc.CheckReferences(findings)
	}

	return warnings, findings, referenceErr, nil
}

type validationReport struct {
	text     string
	problems int
}

// newValidationReport lays out the problems of the config file at path, one
// section per file: the config's own findings, then those referenceErr holds
// for each file the config refers to. Anything else in referenceErr is a
// problem with the config.
func newValidationReport(path string, findings []configcheck.Finding, referenceErr error) validationReport {
	var files []string
	lines := map[string][]string{}
	add := func(file string, problems []configcheck.Finding) {
		if _, seen := lines[file]; !seen && len(problems) > 0 {
			files = append(files, file)
		}
		for _, f := range problems {
			lines[file] = append(lines[file], f.String())
		}
	}

	add(path, findings)
	for _, leaf := range errorLeaves(referenceErr) {
		file, problems := path, leaf
		if fileErr, ok := errors.AsType[*FileError](leaf); ok {
			file, problems = fileErr.Path, fileErr.Err
		}

		inFile := configcheck.NewCollector()
		inFile.Add(problems)
		add(file, inFile.Findings())
	}

	var text strings.Builder
	var problems int
	for _, file := range files {
		text.WriteString(file + ":\n")
		for _, line := range lines[file] {
			text.WriteString("  " + line + "\n")
			problems++
		}
	}

	return validationReport{text: text.String(), problems: problems}
}

// errorLeaves returns the errors joined into err, or err itself. A nil err has
// none.
func errorLeaves(err error) []error {
	if err == nil {
		return nil
	}
	joined, ok := err.(interface{ Unwrap() []error }) //nolint:errorlint // inspects err's own Unwrap, not the chain
	if !ok {
		return []error{err}
	}

	var leaves []error
	for _, e := range joined.Unwrap() {
		leaves = append(leaves, errorLeaves(e)...)
	}

	return leaves
}
