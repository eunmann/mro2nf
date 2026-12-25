package types

import (
	"errors"
	"fmt"

	"github.com/martian-lang/martian/martian/syntax"
)

// errNoSchema reports a type no JSON Schema describes.
var errNoSchema = errors.New("type has no JSON Schema")

// JSON Schema types.
const (
	JSONString  = "string"
	JSONObject  = "object"
	JSONBoolean = "boolean"
	JSONInteger = "integer"
)

// nf-schema's path formats.
const (
	formatFile = "file-path"
	formatPath = "path"
)

// Schema is the JSON Schema of a value of a Martian type, as nf-schema's
// nextflow_schema.json declares a param.
type Schema struct {
	// Type is a JSON Schema type's name, or the list of the types of a
	// nullable value; nil for any type.
	Type                 any                `json:"type,omitempty"`
	Format               string             `json:"format,omitempty"`
	Items                *Schema            `json:"items,omitempty"`
	Properties           map[string]*Schema `json:"properties,omitempty"`
	AdditionalProperties *Schema            `json:"additionalProperties,omitempty"`
	Required             []string           `json:"required,omitempty"`
	AnyOf                []*Schema          `json:"anyOf,omitempty"`
}

// nullable is s admitting null, as Martian takes a null struct member,
// array item or map value of any type. A whole param's null needs no type:
// nf-schema's meta-schema gives a param one.
func nullable(s *Schema) *Schema {
	n := *s
	n.Type = []any{s.Type, "null"}

	return &n
}

// Split is the JSON Schema of Martian's invocation form of a split whose
// elements are of schema elem (core/runtime.go convertToExp): an object
// whose split member is an array or a map of them.
func Split(elem *Schema) *Schema {
	elem = nullable(elem)

	return &Schema{
		Type: JSONObject,
		Properties: map[string]*Schema{
			"split": {AnyOf: []*Schema{{Type: "array", Items: elem}, {Type: JSONObject, AdditionalProperties: elem}}},
		},
		Required: []string{"split"},
	}
}

// Schema returns the JSON Schema of a value of the type id names. A file
// type is a string of format file-path; Martian's path is a string of
// format path, which nf-schema admits as a file or a directory, as Martian
// gives path the file kind file has (syntax.BuiltinType.IsFile). A map is
// an object, a typed map's members of its element type, and a struct an
// object of its members.
func (t *Table) Schema(id syntax.TypeId) (*Schema, error) {
	typ, err := t.Type(id)
	if err != nil {
		return nil, err
	}

	return t.schema(typ)
}

func (t *Table) schema(typ syntax.Type) (*Schema, error) {
	switch tt := typ.(type) {
	case *syntax.BuiltinType:
		return builtinSchema(tt)
	case *syntax.UserType:
		return &Schema{Type: JSONString, Format: formatFile}, nil
	case *syntax.ArrayType:
		items, err := t.schema(t.elemType(tt))
		if err != nil {
			return nil, err
		}

		return &Schema{Type: "array", Items: nullable(items)}, nil
	case *syntax.TypedMapType:
		elem, err := t.schema(tt.Elem)
		if err != nil {
			return nil, err
		}

		return &Schema{Type: JSONObject, AdditionalProperties: nullable(elem)}, nil
	case *syntax.StructType:
		props := make(map[string]*Schema, len(tt.Members))

		for _, m := range tt.Members {
			s, err := t.Schema(m.Tname)
			if err != nil {
				return nil, fmt.Errorf("member %s: %w", m.Id, err)
			}

			props[m.Id] = nullable(s)
		}

		return &Schema{Type: JSONObject, Properties: props}, nil
	default:
		return nil, fmt.Errorf("%w: %s", errNoSchema, typ.String())
	}
}

func builtinSchema(b *syntax.BuiltinType) (*Schema, error) {
	switch b.Id {
	case syntax.KindInt:
		return &Schema{Type: JSONInteger}, nil
	case syntax.KindFloat:
		return &Schema{Type: "number"}, nil
	case syntax.KindBool:
		return &Schema{Type: JSONBoolean}, nil
	case syntax.KindString:
		return &Schema{Type: JSONString}, nil
	case syntax.KindFile:
		return &Schema{Type: JSONString, Format: formatFile}, nil
	case syntax.KindPath:
		return &Schema{Type: JSONString, Format: formatPath}, nil
	case syntax.KindMap:
		return &Schema{Type: JSONObject}, nil
	default:
		return nil, fmt.Errorf("%w: %s", errNoSchema, b.Id)
	}
}
