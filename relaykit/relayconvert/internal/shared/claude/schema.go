package claude

import (
	"reflect"
	"slices"
)

func FunctionParametersToInputSchema(parameters any) map[string]any {
	params, _ := parameters.(map[string]any)
	schema := make(map[string]any, len(params)+2)
	for key, value := range params {
		schema[key] = value
	}
	if schema["type"] == nil {
		schema["type"] = "object"
	}
	if schema["properties"] == nil {
		schema["properties"] = map[string]any{}
	}
	schema, _ = FlattenInputSchema(schema)
	return schema
}

// FlattenInputSchema merges top-level object combinations that Claude rejects.
func FlattenInputSchema(schema map[string]any) (map[string]any, []string) {
	var flattened []string
	for _, key := range []string{"oneOf", "anyOf", "allOf"} {
		if _, exists := schema[key]; exists {
			flattened = append(flattened, key)
		}
	}
	if len(flattened) == 0 {
		return schema, nil
	}

	constraints := make(map[string][]any)
	addProperties := func(destination map[string][]any, object map[string]any) {
		properties, _ := object["properties"].(map[string]any)
		for name, property := range properties {
			destination[name] = appendPropertyConstraint(destination[name], property)
		}
	}
	required := requiredSchemaProperties(schema)
	addProperties(constraints, schema)
	for _, key := range flattened {
		branches, _ := schema[key].([]any)
		// Each alternative group is one constraint alongside the top-level
		// properties. The individual branches of allOf are conjunctive.
		alternatives := make(map[string][]any)
		var branchRequired []string
		for index, branch := range branches {
			object, _ := branch.(map[string]any)
			names := requiredSchemaProperties(object)
			if key == "allOf" {
				addProperties(constraints, object)
				branchRequired = appendSchemaProperties(branchRequired, names)
				continue
			}
			addProperties(alternatives, object)
			if index == 0 {
				branchRequired = names
			} else {
				branchRequired = slices.DeleteFunc(branchRequired, func(name string) bool { return !slices.Contains(names, name) })
			}
		}
		for name, options := range alternatives {
			combined := combinePropertyConstraints("anyOf", options)
			constraints[name] = appendPropertyConstraint(constraints[name], combined)
		}
		required = appendSchemaProperties(required, branchRequired)
	}
	merged := make(map[string]any, len(schema)+2)
	for key, value := range schema {
		if !slices.Contains(flattened, key) {
			merged[key] = value
		}
	}
	properties := make(map[string]any, len(constraints))
	for name, options := range constraints {
		properties[name] = combinePropertyConstraints("allOf", options)
	}
	merged["type"] = "object"
	merged["properties"] = properties
	if len(required) == 0 {
		delete(merged, "required")
	} else {
		merged["required"] = required
	}
	return merged, flattened
}

func appendPropertyConstraint(options []any, constraint any) []any {
	if slices.ContainsFunc(options, func(other any) bool { return reflect.DeepEqual(other, constraint) }) {
		return options
	}
	return append(options, constraint)
}

func combinePropertyConstraints(keyword string, options []any) any {
	if len(options) == 1 {
		return options[0]
	}
	return map[string]any{keyword: options}
}

func requiredSchemaProperties(schema map[string]any) []string {
	values, _ := schema["required"].([]any)
	var names []string
	for _, value := range values {
		if name, ok := value.(string); ok && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

func appendSchemaProperties(names, additional []string) []string {
	for _, name := range additional {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}
