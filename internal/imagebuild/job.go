// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/distribution/reference"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

// JobSpec fixes the accepted inputs. Public ARGs and Secret references remain
// distinct; no Vault values, Docker credentials or mutable source paths occur.
type JobSpec struct {
	Schema                          uint8
	Cluster                         [32]byte
	Tenant, ID                      string
	Version                         [32]byte
	Number                          uint64
	Scope                           UploadScope
	Seal                            SealReceipt
	Context                         ContextSpec
	Policy                          Policy
	ContextRevision, PolicyRevision uint64
	RegistryAuthority               string
	RegistryGeneration              uint64
	RegistrySpec                    [32]byte
	Commit                          string `json:",omitempty"`
	CreatedAt                       uint64
	// Folder replaces Version, Number, Scope, Seal and ContextRevision, which
	// are then zero, and Context.ID is empty.
	Folder *FolderInput `json:",omitempty"`
}

// Root is the node storage root the job's input and workspace are on.
func (s JobSpec) Root() nodestorage.Reference {
	if s.Folder != nil {
		return s.Folder.Root
	}
	return s.Scope.Root
}

// Dockerfile is the path of the Dockerfile inside the job's context.
func (s JobSpec) Dockerfile() string {
	if s.Folder != nil {
		return s.Folder.Dockerfile
	}
	return s.Scope.Dockerfile
}

func (s JobSpec) Digest() [32]byte { return digestJSON("sfc-imagebuild-job-1", s) }
func (s JobSpec) Shape() error {
	context := s.Context
	if s.Folder != nil {
		// No build context can have an empty ID; the rules of the other
		// fields are the same.
		if context.ID != "" {
			return ErrInvalid
		}
		context.ID = "folder"
	}
	if s.Schema != 1 || !lifecycle.ValidID(s.ID) || s.Cluster == ([32]byte{}) || s.Policy.Validate(s.Cluster) != nil || context.Validate() != nil || !context.Under(s.Policy) || s.Context.Tenant != s.Tenant || s.PolicyRevision == 0 || s.RegistryGeneration == 0 || s.RegistrySpec == ([32]byte{}) || s.CreatedAt == 0 || s.CreatedAt > math.MaxInt64-s.Policy.Seconds || s.Root() != s.Context.Root || s.Dockerfile() != s.Context.Dockerfile || !s.validInput() {
		return ErrInvalid
	}
	if s.Commit != "" && (len(s.Commit) != 40 || strings.IndexFunc(s.Commit, func(r rune) bool { return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') }) >= 0) {
		return ErrInvalid
	}
	if _, err := s.OutputTags(); err != nil {
		return err
	}
	return nil
}

// validInput holds exactly one of Folder and Scope with Seal.
func (s JobSpec) validInput() bool {
	if s.Folder != nil {
		return s.Scope == (UploadScope{}) && reflect.ValueOf(s.Seal).IsZero() && s.Version == ([32]byte{}) && s.Number == 0 && s.ContextRevision == 0 && s.Folder.valid(s.Cluster) && s.Folder.Bytes <= s.Policy.WorkspaceBytes
	}
	return s.Scope.Validate() == nil && s.Scope.Cluster == s.Cluster && s.Scope.Tenant == s.Tenant && s.Scope.Context == s.Context.ID && s.Seal.Schema == 1 && s.Seal.Scope == s.Scope.Hash() && s.Seal.ZIP == s.Scope.Digest && s.Seal.Tree != ([32]byte{}) && s.Seal.Entries != 0 && s.Seal.Entries <= MaxTreeEntries && s.Seal.ExpandedBytes >= 0 && s.Seal.ExpandedBytes <= s.Scope.ExpandedLimit && s.Seal.ExpandedBytes <= s.Policy.WorkspaceBytes && len(s.Seal.Signature) == ed25519.SignatureSize && s.Version == VersionID(s.Seal) && s.Number != 0 && s.ContextRevision != 0
}
func (s JobSpec) Validate() error {
	if s.Shape() != nil || s.Folder == nil && !s.Seal.Valid(s.Scope) {
		return ErrInvalid
	}
	return nil
}
func (s JobSpec) OutputRepository() string { return s.RegistryAuthority + "/" + s.Context.Repository }
func (s JobSpec) OutputTags() ([]string, error) {
	name, err := reference.ParseNormalizedNamed(s.OutputRepository())
	if err != nil || !reference.IsNameOnly(name) || name.Name() != s.OutputRepository() || reference.Domain(name) != s.RegistryAuthority {
		return nil, ErrInvalid
	}
	var out []string
	for _, rule := range s.Context.Tags {
		// A folder build has no version number.
		if strings.Contains(rule, "{commit}") && s.Commit == "" || strings.Contains(rule, "{version}") && s.Folder != nil {
			return nil, ErrInvalid
		}
		tag := strings.ReplaceAll(strings.ReplaceAll(rule, "{version}", fmt.Sprint(s.Number)), "{commit}", s.Commit)
		n, err := reference.WithTag(name, tag)
		if err != nil || slices.Contains(out, n.String()) {
			return nil, ErrInvalid
		}
		out = append(out, n.String())
	}
	if len(out) == 0 {
		return nil, ErrInvalid
	}
	return out, nil
}
func (s JobSpec) Own() JobSpec {
	s.Context = s.Context.Own()
	s.Policy.Nodes = slices.Clone(s.Policy.Nodes)
	s.Policy.Platforms = slices.Clone(s.Policy.Platforms)
	s.Seal.Signature = slices.Clone(s.Seal.Signature)
	if s.Folder != nil {
		folder := *s.Folder
		s.Folder = &folder
	}
	return s
}

type JobResult struct {
	Code, Image string
	Bytes       int64
	// Reason is the server's one-line cause of a failure (MaxResultReason
	// bytes, no secrets): what a user reads after the code.
	Reason string `json:",omitempty"`
}

// MaxResultReason bounds JobResult.Reason.
const MaxResultReason = 512

var (
	resultURLUser  = regexp.MustCompile(`://[^/@\s]*@`)
	resultURLQuery = regexp.MustCompile(`(://[^\s?]*)\?[^\s]*`)
)

// ResultReason makes text a JobResult.Reason: one line, URL user info and
// query strings removed (they can carry credentials), cut to fit.
func ResultReason(text string) string {
	text = strings.Join(strings.Fields(strings.Map(func(c rune) rune {
		if unicode.IsControl(c) {
			return ' '
		}
		return c
	}, text)), " ")
	text = resultURLUser.ReplaceAllString(text, "://")
	text = resultURLQuery.ReplaceAllString(text, "$1")
	for len(text) > MaxResultReason || !utf8.ValidString(text) {
		text = text[:min(len(text), MaxResultReason)-1]
	}
	return text
}

func validResultReason(reason string) bool {
	return len(reason) <= MaxResultReason && utf8.ValidString(reason) && !strings.ContainsFunc(reason, unicode.IsControl)
}

func (r JobResult) Valid(s JobSpec) bool {
	if r.Code == "OK" {
		n, err := parseCanonical(r.Image)
		return err == nil && n.Name() == s.OutputRepository() && n.Digest().Algorithm().String() == "sha256" && r.Bytes > 0 && r.Bytes <= MaxExpandedBytes && r.Reason == ""
	}
	switch r.Code {
	case "UNTRUSTED_BASE", "TIMEOUT", "SOURCE_FETCH", "BUILD_FAILED", "CANCELLED", "PERMISSION_REVOKED", "CONFLICT", "STORAGE_UNAVAILABLE", "REGISTRY_UNAVAILABLE":
		return r.Image == "" && r.Bytes == 0 && validResultReason(r.Reason)
	}
	return false
}

type JobClosure struct {
	Schema      uint8
	Job, Native [32]byte
	// Builder is the image ID the build container was created from. Empty
	// when no container was created.
	Builder   string `json:",omitempty"`
	Result    JobResult
	At        uint64
	Signature []byte
}

func JobClosureBytes(r JobClosure) []byte {
	r.Signature = nil
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-imagebuild-job-closure-1\x00"), raw...)
}
func (c JobClosure) Valid(s JobSpec) bool {
	key := s.Root().Key
	return c.Schema == 1 && (c.Builder == "" || nativeImageID(c.Builder)) && c.Job == s.Digest() && c.Native != ([32]byte{}) && c.At >= s.CreatedAt && c.At <= math.MaxInt64 && c.Result.Valid(s) && ed25519.Verify(key[:], JobClosureBytes(c), c.Signature)
}

type JobRun struct {
	Spec     JobSpec
	Revision uint64
	Phase    string
	Cancel   bool
	Inputs   []FrozenSource `json:",omitempty"`
	// Builder is the build container's image, resolved from the policy's
	// reference once at begin for this job only. BuilderLocal is set when
	// the registry did not answer and the node's last pulled copy was used.
	Builder      *FrozenSource `json:",omitempty"`
	BuilderLocal string        `json:",omitempty"`
	Closure      *JobClosure   `json:",omitempty"`
}

func (r JobRun) Terminal() bool { return r.Closure != nil }
func (r JobRun) Shape() error {
	if r.Spec.Shape() != nil || r.Revision == 0 || ValidateJobInputs(r.Spec, r.Inputs) != nil || r.Phase == "queued" && (len(r.Inputs) != 0 || r.Builder != nil) || validJobBuilder(r.Spec, r.Builder, r.BuilderLocal, false) != nil {
		return ErrInvalid
	}
	switch r.Phase {
	case "queued", "running", "unknown":
		if r.Closure != nil {
			return ErrInvalid
		}
	case "succeeded", "failed", "cancelled":
		if r.Closure == nil || r.Closure.Schema != 1 || r.Closure.Job != r.Spec.Digest() || r.Closure.Native == ([32]byte{}) || !r.Closure.Result.Valid(r.Spec) || r.Closure.At < r.Spec.CreatedAt || r.Closure.At > math.MaxInt64 || len(r.Closure.Signature) != ed25519.SignatureSize || r.Phase != jobFinalPhase(r.Closure.Result.Code) || r.Phase == "cancelled" && !r.Cancel {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	return nil
}
func NewJob(s JobSpec) (JobRun, error) {
	if s.Validate() != nil {
		return JobRun{}, ErrInvalid
	}
	return JobRun{Spec: s.Own(), Revision: 1, Phase: "queued"}, nil
}
func (r JobRun) RequestCancel(expected uint64) (JobRun, error) {
	if r.Shape() != nil || r.Terminal() || r.Cancel || expected != r.Revision || r.Revision == math.MaxUint64 {
		return JobRun{}, ErrConflict
	}
	r.Cancel = true
	r.Revision++
	return r, nil
}
func (r JobRun) Begin(expected uint64, at uint64, inputs []FrozenSource, builder *FrozenSource, local string) (JobRun, error) {
	if r.Shape() != nil || r.Phase != "queued" || r.Cancel || expected != r.Revision || r.Revision == math.MaxUint64 || at < r.Spec.CreatedAt || at >= r.Spec.CreatedAt+r.Spec.Policy.Seconds || ValidateJobInputs(r.Spec, inputs) != nil || ValidateJobBuilder(r.Spec, builder, local) != nil {
		return JobRun{}, ErrConflict
	}
	r.Inputs = slices.Clone(inputs)
	b := *builder
	r.Builder, r.BuilderLocal = &b, local
	r.Phase = "running"
	r.Revision++
	return r, nil
}
func ValidateJobInputs(spec JobSpec, inputs []FrozenSource) error {
	if len(inputs) > 128 {
		return ErrInvalid
	}
	raw, _ := json.Marshal(inputs)
	if len(raw) > 16<<10 {
		return ErrInvalid
	}
	for _, input := range inputs {
		s := input.Source
		if !s.Valid() || s.Kind == BuilderKind || !slices.Contains(spec.Policy.Platforms, s.Platform) {
			return ErrInvalid
		}
	}
	_, err := SourcePolicy(inputs)
	return err
}
func (r JobRun) Uncertain(expected uint64) (JobRun, error) {
	if r.Shape() != nil || r.Phase != "running" || expected != r.Revision || r.Revision == math.MaxUint64 {
		return JobRun{}, ErrConflict
	}
	r.Phase = "unknown"
	r.Revision++
	return r, nil
}
func (r JobRun) Complete(expected uint64, closure JobClosure) (JobRun, error) {
	if r.Shape() != nil || r.Terminal() || expected != r.Revision || r.Revision == math.MaxUint64 || !closure.Valid(r.Spec) || r.Phase == "queued" && closure.Result.Code == "OK" || closure.Result.Code == "CANCELLED" && !r.Cancel {
		return JobRun{}, ErrConflict
	}
	closure.Signature = slices.Clone(closure.Signature)
	r.Closure = &closure
	r.Phase = jobFinalPhase(closure.Result.Code)
	r.Revision++
	return r, nil
}
func jobFinalPhase(code string) string {
	if code == "OK" {
		return "succeeded"
	}
	if code == "CANCELLED" {
		return "cancelled"
	}
	return "failed"
}
