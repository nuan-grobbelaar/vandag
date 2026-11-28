package mcpserver

import (
	"github.com/google/jsonschema-go/jsonschema"
)

// schemaNode is the schema type, shortened.
type schemaNode = jsonschema.Schema

// inputSchemaFor infers the input schema of T like mcp.AddTool does and lets
// patch adjust it (to add what struct tags cannot say, like an enum).
func inputSchemaFor[T any](patch func(props map[string]*schemaNode)) *jsonschema.Schema {
	s, err := jsonschema.For[T](nil)
	if err != nil {
		panic("mcpserver: input schema: " + err.Error())
	}
	patch(s.Properties)
	return s
}
