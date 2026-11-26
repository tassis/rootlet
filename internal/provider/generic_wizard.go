package provider

import (
	"context"
	"encoding/json"

	"github.com/tassis/rootlet/internal/server"
)

type GenericWizard struct{}

func (w GenericWizard) Describe(ctx context.Context, draft OnboardingDraft) (OnboardingDescription, error) {
	result := OnboardingDescription{Groups: []FieldGroup{}, MissingParameters: []string{}, Diagnostics: RuntimeDiagnostics(draft)}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	codec, ok := server.GenericCodecs(draft.Kind)
	if !ok {
		return result, &server.Problem{Category: server.ProblemInvalid, Code: "unsupported-kind", Message: "The selected provider is not supported."}
	}
	options := []Option{}
	for _, family := range []string{server.FamilyJava, server.FamilyScript, server.FamilyExec} {
		value, _ := json.Marshal(family)
		options = append(options, Option{Value: value, Label: family})
	}
	fields := []Field{{Key: "name", Label: "Name", Type: FieldText}, {Key: "process.family", Label: "Process family", Type: FieldSelect, Required: true, Options: options, OptionsStatus: OptionsReady}}
	if draft.Setup == nil {
		result.MissingParameters = append(result.MissingParameters, "setup")
	}
	if draft.Process == nil {
		result.MissingParameters = append(result.MissingParameters, "process")
	} else {
		switch draft.Process.Family {
		case server.FamilyJava:
			fields = append(fields, Field{Key: "runtimeId", Label: "Runtime", Type: FieldText, SuggestedValue: json.RawMessage(`"auto"`)}, Field{Key: "process.java.jar", Label: "JAR path", Type: FieldText, Required: true}, Field{Key: "process.java.jvmArgs", Label: "JVM arguments", Type: FieldArgv}, Field{Key: "process.java.args", Label: "Server arguments", Type: FieldArgv})
		case server.FamilyScript:
			fields = append(fields, Field{Key: "process.script.unix", Label: "Unix script", Type: FieldText}, Field{Key: "process.script.windows", Label: "Windows script", Type: FieldText}, Field{Key: "process.script.args", Label: "Script arguments", Type: FieldArgv})
		case server.FamilyExec:
			fields = append(fields, Field{Key: "process.exec.command", Label: "Executable", Type: FieldText, Required: true}, Field{Key: "process.exec.args", Label: "Arguments", Type: FieldArgv})
		}
	}
	result.Groups = append(result.Groups, FieldGroup{ID: "runtime", Label: "Runtime", Fields: fields})
	if draft.Setup != nil && draft.Process != nil {
		input, err := draft.DefinitionInput()
		if err != nil {
			return result, err
		}
		normalized, diagnostics := codec.Normalize(input)
		result.Diagnostics = append(result.Diagnostics, diagnostics...)
		result.Diagnostics = append(result.Diagnostics, draft.CommonDiagnostics(normalized)...)
	}
	result.CanSubmit = len(result.MissingParameters) == 0 && len(result.Diagnostics) == 0
	return result, nil
}
