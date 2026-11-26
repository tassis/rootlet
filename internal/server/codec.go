package server

import "encoding/json"

// DefinitionEnvelope contains only shared instance and execution configuration.
// The existing Definition remains the legacy consumer model until the cutover.
type DefinitionEnvelope struct {
	Name    *string `json:"name"`
	Kind    string  `json:"kind"`
	Setup   Setup   `json:"setup"`
	Process Process `json:"process"`
}

// ProviderDefinition carries normalized common fields and canonical provider
// configuration. Config must be decoded and validated by the selected codec;
// json.RawMessage is a transport boundary, not permission to skip validation.
type ProviderDefinition struct {
	DefinitionEnvelope
	Config json.RawMessage `json:"config"`
}

func (d Definition) ProviderDefinition() ProviderDefinition {
	return ProviderDefinition{DefinitionEnvelope: DefinitionEnvelope{Name: d.Name, Kind: d.Kind, Setup: d.Setup, Process: d.Process}, Config: d.Config}
}

func (d ProviderDefinition) Definition() Definition {
	return Definition{Name: d.Name, Kind: d.Kind, Setup: d.Setup, Process: d.Process, Config: d.Config}
}

// ProviderLocalState combines common acquisition authority and the genuinely
// provider-private payload for policy validation. Storage persists each once.
type ProviderLocalState struct {
	Managed *ManagedLocalState `json:"managed,omitempty"`
	Data    json.RawMessage    `json:"data"`
}

// DefinitionSnapshot owns an immutable serialized definition and an immutable
// view of the common fields explicitly present in the original input. Presence
// is supplied by the trusted decoder, never by a client completion flag.
type DefinitionSnapshot struct {
	definition string
	declared   map[string]struct{}
}

func NewDefinitionSnapshot(definition ProviderDefinition, declaredFields []string) (DefinitionSnapshot, error) {
	data, err := json.Marshal(definition)
	if err != nil {
		return DefinitionSnapshot{}, err
	}
	declared := make(map[string]struct{}, len(declaredFields))
	for _, field := range declaredFields {
		declared[field] = struct{}{}
	}
	return DefinitionSnapshot{definition: string(data), declared: declared}, nil
}

// Decode returns owned values, including new slices/pointers for common process
// options and provider config. Mutating them cannot change the comparison input.
func (s DefinitionSnapshot) Decode() (ProviderDefinition, error) {
	var definition ProviderDefinition
	err := json.Unmarshal([]byte(s.definition), &definition)
	return definition, err
}

// Declared distinguishes omission from an explicit zero/empty common value.
// For example a codec may default an omitted process.stop but not replace an
// explicitly provided malformed stop policy.
func (s DefinitionSnapshot) Declared(path string) bool {
	_, ok := s.declared[path]
	return ok
}

// AdoptionInput identifies a root-relative file whose bytes are adoption input.
// Storage validates containment and supplies its verified SHA-256 snapshot.
type AdoptionInput struct {
	Path string
}

type VerifiedInput struct {
	Path   string
	SHA256 string
}

// DeclarationCodec is rootless and does not perform filesystem or network I/O.
// Implementations receive an immutable string snapshot of the bytes read by
// packfile (which retains the original bytes for source verification), never a
// path to reopen. They may fill omitted common defaults, but cannot change Kind
// or override explicitly supplied common fields. Packfile revalidates the result.
type DeclarationCodec interface {
	DecodePortable(source string, input DefinitionSnapshot) (ProviderDefinition, []Diagnostic)
	Normalize(input DefinitionSnapshot) (ProviderDefinition, []Diagnostic)
	// EncodePortable returns only the selected kind's configuration table.
	// Packfile owns the common envelope, root assembly and collision checks.
	EncodePortable(definition DefinitionSnapshot) ([]byte, error)
}

// ProviderStatePolicy owns provider-private state rules, not its persistence.
// Only storage obtains verified inputs; only serverconfig commits transitions
// against the expected revision. Clients never submit provider state.
type ProviderStatePolicy interface {
	AdoptionInputs(definition DefinitionSnapshot) ([]AdoptionInput, error)
	// Storage supplies an owned copy of the verified value records and retains
	// its own verification baseline. It snapshots the result before validation.
	InitializeLocal(definition DefinitionSnapshot, inputs []VerifiedInput) (ProviderLocalState, error)
	ValidateLocal(definition DefinitionSnapshot, local string) error
	ValidateTransition(definition DefinitionSnapshot, current, next string) error
}

// DefinitionUpdatePolicy distinguishes immutable provider identity from
// editable metadata/runtime options such as Name, heap settings and argv.
type DefinitionUpdatePolicy interface {
	ValidateUpdate(current, next DefinitionSnapshot) error
}

// KindCodec groups the independently consumed configuration policies. It has no
// runtime, HTTP, store or operational-provider dependency, avoiding construction
// and package cycles when storage must validate a document before services exist.
type KindCodec interface {
	DeclarationCodec
	ProviderStatePolicy
	DefinitionUpdatePolicy
}

// CodecLookup is supplied by application composition. A missing kind is an
// unsupported-kind diagnostic, never a fallback to a different provider.
type CodecLookup func(kind string) (KindCodec, bool)
