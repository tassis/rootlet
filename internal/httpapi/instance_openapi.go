package httpapi

import (
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/tassis/rootlet/internal/server"
)

func configureLifecycleOpenAPI(document *huma.OpenAPI) {
	builder := lifecycleSchemaBuilder{document: document}
	builder.build()
}

// Each document gets its own builder; schema construction helpers stay scoped
// here instead of becoming package-level API or shared mutable builder state.
type lifecycleSchemaBuilder struct {
	document *huma.OpenAPI
}

func (b *lifecycleSchemaBuilder) build() {
	document := b.document
	schemas := document.Components.Schemas.Map()
	setup := schemas["Setup"]
	setup.OneOf = []*huma.Schema{
		b.variant("mode", server.SetupManaged, "managed", b.reference("ManagedSetup")),
		b.variant("mode", server.SetupHook, "hook", b.reference("HookSetup")),
		b.variant("mode", server.SetupExternal, "external", b.reference("ExternalSetup")),
	}
	setup.Type, setup.Properties, setup.Required = "", nil, nil
	setup.Discriminator = &huma.Discriminator{PropertyName: "mode"}

	localSetup := schemas["LocalSetup"]
	localSetup.OneOf = []*huma.Schema{
		b.variant("mode", server.SetupManaged, "managed", b.markerObject()),
		b.variant("mode", server.SetupHook, "hook", b.markerObject()),
		b.variant("mode", server.SetupExternal, "external", b.markerObject()),
	}
	localSetup.Type, localSetup.Properties, localSetup.Required = "", nil, nil
	localSetup.Discriminator = &huma.Discriminator{PropertyName: "mode"}

	process := schemas["Process"]
	process.OneOf = []*huma.Schema{
		b.processVariant(server.FamilyJava, "java", b.reference("JavaProcess")),
		b.processVariant(server.FamilyScript, "script", b.reference("ScriptProcess")),
		b.processVariant(server.FamilyExec, "exec", b.reference("ExecProcess")),
	}
	process.Type, process.Properties, process.Required = "", nil, nil
	process.Discriminator = &huma.Discriminator{PropertyName: "family"}

	stop := schemas["StopPolicy"]
	stopProperties := stop.Properties
	stopRequired := []string{"method", "command", "timeoutSeconds"}
	stdinStop := b.variantWithProperties("method", "stdin", stopProperties, stopRequired)
	stdinStop.Properties["command"] = b.nonNullable(stopProperties["command"])
	stdinStop.Properties["timeoutSeconds"] = b.nonNullable(stopProperties["timeoutSeconds"])
	terminateStop := b.variantWithProperties("method", "terminate", stopProperties, stopRequired)
	terminateStop.Properties["command"] = b.null()
	terminateStop.Properties["timeoutSeconds"] = b.nonNullable(stopProperties["timeoutSeconds"])
	killStop := b.variantWithProperties("method", "kill", stopProperties, stopRequired)
	killStop.Properties["command"] = b.null()
	killStop.Properties["timeoutSeconds"] = b.null()
	stop.OneOf = []*huma.Schema{stdinStop, terminateStop, killStop}
	stop.Type, stop.Properties, stop.Required = "", nil, nil
	stop.Discriminator = &huma.Discriminator{PropertyName: "method"}

	javaProcess := schemas["JavaProcess"]
	javaProperties := javaProcess.Properties
	commonJavaRequired := []string{"minimumVersion", "initialHeap", "maximumHeap", "jvmArgs", "args"}
	explicitJavaRequired := append([]string{"mode", "jar", "unixArgsFile", "windowsArgsFile"}, commonJavaRequired...)
	managedJava := &huma.Schema{Type: huma.TypeObject, AdditionalProperties: false, Properties: b.selectedProperties(javaProperties, commonJavaRequired...), Required: commonJavaRequired}
	jarJava := b.variantWithProperties("mode", server.JavaModeJar, javaProperties, explicitJavaRequired)
	jarJava.Properties["jar"] = b.nonNullable(javaProperties["jar"])
	jarJava.Properties["unixArgsFile"] = b.null()
	jarJava.Properties["windowsArgsFile"] = b.null()
	argfileJava := b.variantWithProperties("mode", server.JavaModeArgfile, javaProperties, explicitJavaRequired)
	argfileJava.Properties["jar"] = b.null()
	argfileJava.AnyOf = []*huma.Schema{
		{Type: huma.TypeObject, AdditionalProperties: true, Properties: map[string]*huma.Schema{"unixArgsFile": b.nonNullable(javaProperties["unixArgsFile"])}, Required: []string{"unixArgsFile"}},
		{Type: huma.TypeObject, AdditionalProperties: true, Properties: map[string]*huma.Schema{"windowsArgsFile": b.nonNullable(javaProperties["windowsArgsFile"])}, Required: []string{"windowsArgsFile"}},
	}
	javaProcess.OneOf = []*huma.Schema{managedJava, jarJava, argfileJava}
	javaProcess.Type, javaProcess.Properties, javaProcess.Required = "", nil, nil
	for _, schema := range []*huma.Schema{setup, localSetup, process, stop, javaProcess} {
		schema.PrecomputeMessages()
	}
	// Provider-owned JSON is an object, not a core game schema. Draft common
	// objects are intentionally partial; describe validates completeness itself.
	schemas["Definition"].Properties["config"] = b.opaqueObject()
	draft := &huma.Schema{Type: huma.TypeObject, AdditionalProperties: false, Properties: map[string]*huma.Schema{
		"kind": {Type: huma.TypeString}, "name": {Type: huma.TypeString, Nullable: true},
		"setup": b.partialObject(), "process": b.partialObject(),
		"runtimeId": {Type: huma.TypeString}, "config": b.partialObject(),
	}, Required: []string{"kind"}}
	draft.PrecomputeMessages()
	document.Paths["/api/v1/onboarding/describe"].Post.RequestBody.Content["application/json"].Schema = draft
	bootstrapSchema := document.Paths["/api/v1/instance/bootstrap"].Post.RequestBody.Content["application/json"].Schema
	if bootstrapSchema.Ref != "" {
		bootstrapSchema = schemas[strings.TrimPrefix(bootstrapSchema.Ref, "#/components/schemas/")]
	}
	bootstrapSchema.Properties["draft"] = draft
	updateSchema := document.Paths["/api/v1/instance/draft"].Put.RequestBody.Content["application/json"].Schema
	if updateSchema.Ref != "" {
		updateSchema = schemas[strings.TrimPrefix(updateSchema.Ref, "#/components/schemas/")]
	}
	updateSchema.Properties["draft"] = draft
}

func (b *lifecycleSchemaBuilder) reference(name string) *huma.Schema {
	return &huma.Schema{Ref: "#/components/schemas/" + name}
}

func (b *lifecycleSchemaBuilder) variant(discriminator, value, field string, fieldSchema *huma.Schema) *huma.Schema {
	return &huma.Schema{Type: huma.TypeObject, AdditionalProperties: false, Properties: map[string]*huma.Schema{
		discriminator: {Type: huma.TypeString, Const: value}, field: fieldSchema,
	}, Required: []string{discriminator, field}}
}

func (b *lifecycleSchemaBuilder) processVariant(family, field string, fieldSchema *huma.Schema) *huma.Schema {
	return &huma.Schema{Type: huma.TypeObject, AdditionalProperties: false, Properties: map[string]*huma.Schema{
		"family": {Type: huma.TypeString, Const: family}, field: fieldSchema, "stop": b.reference("StopPolicy"),
	}, Required: []string{"family", field, "stop"}}
}

func (b *lifecycleSchemaBuilder) nonNullable(schema *huma.Schema) *huma.Schema {
	copy := *schema
	copy.Nullable = false
	return &copy
}

func (b *lifecycleSchemaBuilder) null() *huma.Schema { return &huma.Schema{Type: "null"} }

func (b *lifecycleSchemaBuilder) markerObject() *huma.Schema {
	return &huma.Schema{Type: huma.TypeObject, AdditionalProperties: false}
}

func (b *lifecycleSchemaBuilder) variantWithProperties(discriminator, value string, source map[string]*huma.Schema, required []string) *huma.Schema {
	properties := make(map[string]*huma.Schema, len(source))
	for name, schema := range source {
		properties[name] = schema
	}
	properties[discriminator] = &huma.Schema{Type: huma.TypeString, Const: value}
	return &huma.Schema{Type: huma.TypeObject, AdditionalProperties: false, Properties: properties, Required: required}
}

func (b *lifecycleSchemaBuilder) selectedProperties(source map[string]*huma.Schema, names ...string) map[string]*huma.Schema {
	properties := make(map[string]*huma.Schema, len(names))
	for _, name := range names {
		properties[name] = source[name]
	}
	return properties
}

func (b *lifecycleSchemaBuilder) opaqueObject() *huma.Schema {
	return &huma.Schema{Type: huma.TypeObject, AdditionalProperties: true}
}

func (b *lifecycleSchemaBuilder) partialObject() *huma.Schema {
	schema := b.opaqueObject()
	schema.Nullable = true
	return schema
}
