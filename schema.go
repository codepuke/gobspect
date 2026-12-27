package gobspect

import (
	"cmp"
	"encoding/json"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/codepuke/gobspect/internal/escape"
)

// Schema represents a complete parsed Gob schema comprising multiple type declarations.
type Schema struct {
	Types  []TypeDecl
	Indent string
}

// TypeDecl represents a top-level type declaration in the schema.
type TypeDecl struct {
	// Name is the name the type is declared under: its gob name, or, for a
	// type gob sent without one or under a name another type has, the
	// synthetic name [FormatSchema] gave it.
	Name string
	// ID is the stream type ID of the declared type, the GobTypeID of its
	// values, which [Stream.TypeByID] resolves.
	ID         int
	Kind       TypeKind
	Fields     []FieldDecl // Populated if Kind is TypeStruct
	TargetType string      // Target expression for slices, maps, arrays
	Annotation string      // Opaque type annotations (GobEncoder, etc.)
}

// FieldDecl represents a field within a struct declaration.
type FieldDecl struct {
	Name       string
	Type       string
	Annotation string
}

// SchemaFormatOption configures the rendering of a [Schema].
// Unlike [FormatOption], which applies to value trees, SchemaFormatOption
// covers only the subset of formatting options meaningful for type-declaration output.
type SchemaFormatOption func(*formatConfig)

// SchemaWithColor sets the [ColorScheme] used when rendering a Schema.
// A zero-valued ColorScheme (the default) produces plain text identical to [Schema.String].
func SchemaWithColor(scheme ColorScheme) SchemaFormatOption {
	return func(c *formatConfig) { c.color = scheme }
}

// SchemaWithIndent sets the indentation string used inside struct bodies.
// The default is two spaces.
func SchemaWithIndent(indent string) SchemaFormatOption {
	return func(c *formatConfig) { c.indent = indent }
}

// FormatSchema converts a []TypeInfo slice into an AST-based *Schema with one
// declaration per type a reader of the schema needs to know about.
//
// Every type the stream names is declared under its gob name. Different
// types can share a name, such as two Item types from different packages:
// the one with the lowest type ID keeps the name, and each other is declared
// as "Item_71", after its type ID, or as "typeN" when that name is a gob
// name too. Every reference uses the declared name. Reflect-style
// names of anonymous composites ("[]main.Item", "map[string]*main.Node") and
// anonymous struct literals are not declared; they are written inline, built
// from the type graph, so they refer to other types by the names those are
// declared under ("[]Item", "map[string]Node"; gob flattens the pointer).
//
// gob sends some struct and opaque types with no name at all: the key and
// element types of maps, the element types of arrays, and the element types
// of slices of pointers, when the type is first reached that way. Each one
// reachable from a declared type gets a synthetic
// declaration, named after the type as it appears in its parent's reflect
// name ("zzKey" from "map[main.zzKey]string") when that name is free, and
// "typeN", after its type ID, otherwise. An anonymous composite that refers
// to itself, or whose inline form would be very long, is declared as "typeN"
// too and referred to by that name.
//
// Declarations are sorted by name. Names are stored raw, exactly as they
// appear in the stream; rendering escapes them (see [Schema.FormatTo]).
//
// To control rendering, pass [SchemaFormatOption] values to [Schema.Format] or
// [Schema.FormatTo] after calling FormatSchema.
func FormatSchema(types []TypeInfo) *Schema {
	return newSchemaBuilder(types).build()
}

// String renders the Schema as a human-readable Go-style type declaration block,
// matching the original plain-text formatting exactly.
func (s *Schema) String() string {
	return s.Format()
}

// Format renders the Schema as a string, applying any provided SchemaFormatOptions.
// A zero-valued [ColorScheme] (the default) produces plain text identical to [Schema.String].
func (s *Schema) Format(opts ...SchemaFormatOption) string {
	var sb strings.Builder
	_ = s.FormatTo(&sb, opts...)
	return sb.String()
}

// FormatTo renders the Schema to w, applying any provided SchemaFormatOptions.
// The first write error aborts rendering and is returned.
func (s *Schema) FormatTo(w io.Writer, opts ...SchemaFormatOption) error {
	cfg := &formatConfig{indent: s.Indent}
	if cfg.indent == "" {
		cfg.indent = "  "
	}
	for _, o := range opts {
		o(cfg)
	}
	return schemaFormatTo(w, s, cfg)
}

// JSON returns a compact machine-readable representation of the schema. The
// output is an array of type declarations with stable keys; downstream tools
// (code generators, documentation, compatibility checkers) can consume it
// without parsing Go-style syntax. A name, type, target or annotation that is
// not valid UTF-8 is written as base64, followed by a marker key named after
// it with the value "base64" ("nameEncoding", "typeEncoding",
// "targetEncoding", "annotationEncoding"), as [ToJSON] writes names.
func (s *Schema) JSON() ([]byte, error) {
	return json.Marshal(schemaJSONPayload(s))
}

// JSONIndent is like [Schema.JSON] but formats the output with the given
// indentation (see [encoding/json.MarshalIndent]).
func (s *Schema) JSONIndent(prefix, indent string) ([]byte, error) {
	return json.MarshalIndent(schemaJSONPayload(s), prefix, indent)
}

// schemaJSONPayload builds the ordered map shape we serialize. Each type
// appears as {name, id, kind, fields?, target?, annotation?}. Each text that
// is not valid UTF-8 goes in as base64, beside a marker key named after its
// own, as ToJSON writes names.
func schemaJSONPayload(s *Schema) []map[string]any {
	out := make([]map[string]any, 0, len(s.Types))
	for _, t := range s.Types {
		entry := map[string]any{
			"id":   t.ID,
			"kind": t.Kind.String(),
		}
		putJSONText(entry, "name", t.Name)
		switch t.Kind {
		case TypeStruct:
			fields := make([]map[string]any, 0, len(t.Fields))
			for _, f := range t.Fields {
				m := map[string]any{}
				putJSONText(m, "name", f.Name)
				putJSONText(m, "type", f.Type)
				if f.Annotation != "" {
					putJSONText(m, "annotation", f.Annotation)
				}
				fields = append(fields, m)
			}
			entry["fields"] = fields
		case TypeSlice, TypeArray, TypeMap:
			putJSONText(entry, "target", t.TargetType)
		case TypeGobEncoder, TypeBinaryMarshaler, TypeTextMarshaler:
			putJSONText(entry, "annotation", t.Annotation)
		}
		out = append(out, entry)
	}
	return out
}

// putJSONText sets m[key] to the text s, and, when s is not valid UTF-8,
// m[key+"Encoding"] to the encoding it is written in.
func putJSONText(m map[string]any, key, s string) {
	text, enc := textForJSON(s)
	m[key] = text
	if enc != "" {
		m[key+"Encoding"] = enc
	}
}

// TypeByName locates a top-level type declaration by the name it is
// declared under (see [FormatSchema]).
func (s *Schema) TypeByName(name string) (*TypeDecl, bool) {
	for i := range s.Types {
		if s.Types[i].Name == name {
			return &s.Types[i], true
		}
	}
	return nil, false
}

// schemaFormatTo writes the Schema to w using the given formatConfig for indent
// and color options. Every name and type expression is passed through
// escape.Name: they come from the stream, and Schema keeps them raw.
func schemaFormatTo(w io.Writer, s *Schema, cfg *formatConfig) error {
	clr := cfg.color
	var b strings.Builder
	for i, t := range s.Types {
		b.Reset()
		if i > 0 {
			b.WriteString("\n\n")
		}
		name := clr.TypeHeader.Apply(escape.Name(t.Name))
		keyword := clr.Number.Apply("type") + " "
		switch t.Kind {
		case TypeStruct:
			if len(t.Fields) == 0 {
				b.WriteString(keyword + name + " struct{}")
				break
			}
			// Align the field types in one column.
			names := make([]string, len(t.Fields))
			width := 0
			for i, f := range t.Fields {
				names[i] = escape.Name(f.Name)
				width = max(width, utf8.RuneCountInString(names[i]))
			}
			b.WriteString(keyword + name + " struct {\n")
			for i, f := range t.Fields {
				b.WriteString(cfg.indent)
				b.WriteString(clr.FieldName.Apply(names[i]))
				b.WriteString(strings.Repeat(" ", width-utf8.RuneCountInString(names[i])+2))
				b.WriteString(escape.Name(f.Type))
				if f.Annotation != "" {
					b.WriteString("  " + clr.OpaquePrefix.Apply("// "+escape.Name(f.Annotation)))
				}
				b.WriteString("\n")
			}
			b.WriteString(clr.CloseBrace.Apply("}"))
		case TypeMap, TypeSlice, TypeArray:
			b.WriteString(keyword + name + " " + escape.Name(t.TargetType))
		case TypeGobEncoder, TypeBinaryMarshaler, TypeTextMarshaler:
			b.WriteString(keyword + name + " " + clr.OpaquePrefix.Apply("// "+escape.Name(t.Annotation)))
		default:
			b.WriteString(clr.OpaquePrefix.Apply("// type " + escape.Name(t.Name)))
		}
		if _, err := io.WriteString(w, b.String()); err != nil {
			return err
		}
	}
	return nil
}

// maxSchemaTypeDepth bounds how deeply inline type expressions nest. A
// deeper anonymous type is declared as "typeN" and its own expression built
// afresh from the top, so the builder's recursion stays shallow however long
// a chain of anonymous types a stream defines.
const maxSchemaTypeDepth = 100

// maxInlineTypeExpr is the longest inline type expression the builder
// writes out. Anonymous types that share structure (map[T]T, with T itself
// map[U]U, and so on) double the expression's length per level; past this
// length the type is declared as "typeN" instead, which keeps the schema
// proportional to the type table.
const maxInlineTypeExpr = 256

// schemaBuilder turns a type table into a Schema. Each type's expression is
// computed at most once, so building takes time proportional to the table
// even when anonymous types refer to themselves or to each other.
type schemaBuilder struct {
	byID map[int]TypeInfo

	// declName holds the name each declared type is referred to by.
	declName map[int]string
	// taken maps every declared name to its type ID.
	taken map[string]int
	// hints holds, for a type gob sent without a name, the name it has in
	// its parent's reflect name ("main.zzKey" in "map[main.zzKey]string").
	hints map[int]string
	// expr memoizes the inline expression of anonymous composites.
	expr map[int]string
	// onPath marks the anonymous types whose expression is being built; a
	// reference back to one of them is a cycle.
	onPath map[int]bool
	// target holds the expression a synthetic composite declaration stands
	// for.
	target map[int]string
	// queue lists declared types whose declarations are still to be built.
	queue []int
}

func newSchemaBuilder(types []TypeInfo) *schemaBuilder {
	b := &schemaBuilder{
		byID:     make(map[int]TypeInfo, len(types)),
		declName: make(map[int]string),
		taken:    make(map[string]int),
		hints:    make(map[int]string),
		expr:     make(map[int]string),
		onPath:   make(map[int]bool),
		target:   make(map[int]string),
	}
	for _, ti := range types {
		b.byID[ti.ID] = ti
	}
	return b
}

// build declares every named type, then every type those reach that needs
// a declaration of its own, and returns them sorted by name.
func (b *schemaBuilder) build() *Schema {
	// Named types first, in name order, so their names take precedence over
	// synthetic ones and the walk below is deterministic.
	var named []TypeInfo
	for _, ti := range b.byID {
		if ti.Name != "" && !isMechanicalTypeName(ti.Name) {
			named = append(named, ti)
		}
	}
	slices.SortFunc(named, func(a, c TypeInfo) int {
		return cmp.Or(strings.Compare(a.Name, c.Name), cmp.Compare(a.ID, c.ID))
	})
	// The lowest ID keeps a name several types share. Every gob name is
	// taken before the others are renamed, so a renamed type never takes
	// the name of a type that has it on the wire.
	var renamed []TypeInfo
	for _, ti := range named {
		if _, dup := b.taken[ti.Name]; dup {
			renamed = append(renamed, ti)
			continue
		}
		b.declName[ti.ID] = ti.Name
		b.taken[ti.Name] = ti.ID
		b.queue = append(b.queue, ti.ID)
	}
	for _, ti := range renamed {
		b.declareAs(ti.ID, ti.Name+"_"+strconv.Itoa(ti.ID))
	}

	// Name hints come from the reflect names of anonymous composites.
	ids := slices.Sorted(maps.Keys(b.byID))
	for _, id := range ids {
		if ti := b.byID[id]; isMechanicalTypeName(ti.Name) {
			b.hintComposite(ti, ti.Name)
		}
	}

	schema := &Schema{Indent: "  "}
	for len(b.queue) > 0 {
		id := b.queue[0]
		b.queue = b.queue[1:]
		schema.Types = append(schema.Types, b.decl(id))
	}
	slices.SortStableFunc(schema.Types, func(a, c TypeDecl) int { return strings.Compare(a.Name, c.Name) })
	return schema
}

// hintComposite records name hints for the unnamed key and element types of
// the anonymous composite ti, whose reflect name is name.
func (b *schemaBuilder) hintComposite(ti TypeInfo, name string) {
	keyName, elemName := compositeParts(ti.Kind, name)
	if ti.Key != nil && keyName != "" {
		b.hint(ti.Key.ID, keyName)
	}
	if ti.Elem != nil && elemName != "" {
		b.hint(ti.Elem.ID, elemName)
	}
}

// compositeParts splits name, reflect's name for an anonymous map, slice or
// array type of the given kind, into the names of its key and element types:
// "map[main.K]*main.V" gives "main.K" and "*main.V", and "[]main.T" and
// "[4]main.T" give "" and "main.T". A name that is not of its kind's form,
// such as a named type's, gives "" for both.
//
// gob sends the key and element types of a container unnamed in some
// shapes (see FormatSchema), and these names are all that is left of them:
// the schema declares such types after them, and WithRedactTypes matches
// them by them.
func compositeParts(kind TypeKind, name string) (key, elem string) {
	switch kind {
	case TypeSlice:
		if e, ok := strings.CutPrefix(name, "[]"); ok {
			return "", e
		}
	case TypeArray:
		if i := strings.IndexByte(name, ']'); strings.HasPrefix(name, "[") && i > 0 {
			return "", name[i+1:]
		}
	case TypeMap:
		rest, ok := strings.CutPrefix(name, "map[")
		if !ok {
			return "", ""
		}
		depth := 1
		for i := 0; i < len(rest); i++ {
			switch rest[i] {
			case '[':
				depth++
			case ']':
				depth--
			}
			if depth == 0 {
				return rest[:i], rest[i+1:]
			}
		}
	}
	return "", ""
}

// hint records name as the hint for the type id when gob sent it unnamed,
// and descends into it when it is an unnamed composite.
func (b *schemaBuilder) hint(id int, name string) {
	ti, ok := b.byID[id]
	if !ok || ti.Name != "" {
		return
	}
	name = strings.TrimLeft(name, "*") // gob flattens pointers
	if _, seen := b.hints[id]; seen {
		return
	}
	b.hints[id] = name
	b.hintComposite(ti, name)
}

// decl builds the declaration of the declared type id.
func (b *schemaBuilder) decl(id int) TypeDecl {
	ti := b.byID[id]
	d := TypeDecl{Name: b.declName[id], ID: id, Kind: ti.Kind}
	switch ti.Kind {
	case TypeStruct:
		for _, f := range ti.Fields {
			d.Fields = append(d.Fields, FieldDecl{
				Name:       f.Name,
				Type:       b.ref(f.TypeID, "", 0),
				Annotation: b.annotation(f.TypeID),
			})
		}
	case TypeMap, TypeSlice, TypeArray:
		if t, ok := b.target[id]; ok {
			d.TargetType = t
		} else {
			d.TargetType = b.composite(ti, 0)
		}
	default:
		d.Annotation = b.annotation(id)
	}
	return d
}

// annotation names the encoding interface of an opaque type, or returns ""
// for every other type.
func (b *schemaBuilder) annotation(id int) string {
	switch b.byID[id].Kind {
	case TypeGobEncoder:
		return "GobEncoder"
	case TypeBinaryMarshaler:
		return "BinaryMarshaler"
	case TypeTextMarshaler:
		return "TextMarshaler"
	}
	return ""
}

// ref returns the expression that refers to type id: a builtin's name, a
// declared type's name, or an anonymous composite written inline. A type
// with no declaration yet gets one when it needs it. fallback names an
// undefined type; depth counts the anonymous types being expanded around
// this reference.
func (b *schemaBuilder) ref(id int, fallback string, depth int) string {
	if name, ok := builtinTypeName(id); ok {
		return name
	}
	if name, ok := b.declName[id]; ok {
		return name
	}
	ti, ok := b.byID[id]
	if !ok {
		return cmp.Or(fallback, "?")
	}
	if !isInlineType(ti, b.hints[id]) {
		// A struct or opaque type gob sent unnamed, or under a reflect-style
		// name.
		return b.declare(id, cmp.Or(b.hints[id], ti.Name))
	}
	if e, ok := b.expr[id]; ok {
		return e
	}
	if b.onPath[id] || depth >= maxSchemaTypeDepth {
		// A cycle, or a chain too deep to expand here: declare the type and
		// refer to it by name. A cycle's declaration takes its target from
		// the expansion in progress; a deep type's is built from the top.
		return b.declare(id, "")
	}
	b.onPath[id] = true
	e := b.inline(ti, depth)
	delete(b.onPath, id)
	if name, ok := b.declName[id]; ok {
		// A reference inside the expansion closed a cycle back to id.
		b.target[id] = e
		return name
	}
	if len(e) > maxInlineTypeExpr {
		b.target[id] = e
		return b.declare(id, "")
	}
	b.expr[id] = e
	return e
}

// inline returns the inline expression of an anonymous composite or struct
// literal.
func (b *schemaBuilder) inline(ti TypeInfo, depth int) string {
	if ti.Kind != TypeStruct {
		return b.composite(ti, depth)
	}
	if len(ti.Fields) == 0 {
		return "struct {}"
	}
	parts := make([]string, len(ti.Fields))
	for i, f := range ti.Fields {
		parts[i] = f.Name + " " + b.ref(f.TypeID, "", depth+1)
	}
	return "struct { " + strings.Join(parts, "; ") + " }"
}

// composite returns the expression a map, slice or array type stands for.
func (b *schemaBuilder) composite(ti TypeInfo, depth int) string {
	switch ti.Kind {
	case TypeMap:
		return "map[" + b.typeRef(ti.Key, depth+1) + "]" + b.typeRef(ti.Elem, depth+1)
	case TypeSlice:
		return "[]" + b.typeRef(ti.Elem, depth+1)
	case TypeArray:
		return "[" + strconv.Itoa(ti.Len) + "]" + b.typeRef(ti.Elem, depth+1)
	}
	return "?"
}

// typeRef is ref for a TypeRef, which may be nil and carries a name to fall
// back on when its type is not in the table.
func (b *schemaBuilder) typeRef(r *TypeRef, depth int) string {
	if r == nil {
		return "?"
	}
	return b.ref(r.ID, r.Name, depth)
}

// declare gives the type id a synthetic declaration and returns its name:
// the unqualified hint when that is free, then the qualified hint, then
// "typeN".
func (b *schemaBuilder) declare(id int, hint string) string {
	var candidates []string
	if hint = strings.TrimLeft(hint, "*"); hint != "" {
		short, _ := unqualifiedTypeName(hint)
		candidates = append(candidates, short, hint)
	}
	return b.declareAs(id, candidates...)
}

// declareAs declares the type id under the first of candidates that is
// free, or else "typeN", and returns the name.
func (b *schemaBuilder) declareAs(id int, candidates ...string) string {
	candidates = append(candidates, "type"+strconv.Itoa(id))
	name := ""
	for _, c := range candidates {
		if _, taken := b.taken[c]; !taken {
			name = c
			break
		}
	}
	for n := 2; name == ""; n++ {
		c := "type" + strconv.Itoa(id) + "_" + strconv.Itoa(n)
		if _, taken := b.taken[c]; !taken {
			name = c
		}
	}
	b.declName[id] = name
	b.taken[name] = id
	b.queue = append(b.queue, id)
	return name
}

// isInlineType reports whether references to ti are written inline rather
// than by a declared name: anonymous maps, slices and arrays, and anonymous
// struct literals. hint is the name ti has in its parent's reflect name.
func isInlineType(ti TypeInfo, hint string) bool {
	switch ti.Kind {
	case TypeMap, TypeSlice, TypeArray:
		return true
	case TypeStruct:
		return isStructLiteral(ti.Name) || ti.Name == "" && isStructLiteral(hint)
	}
	return false
}

// isStructLiteral reports whether name is a reflect-style anonymous struct
// type such as "struct { X int }".
func isStructLiteral(name string) bool {
	return strings.HasPrefix(name, "struct {") || strings.HasPrefix(name, "struct{")
}

// isMechanicalTypeName reports whether name is reflect's name for an
// anonymous type: a slice, array, map or pointer, a struct or interface
// literal, a function or a channel. Only such names begin like a type
// literal: "[", "map[", "*", "struct {", "interface {", "func(", "chan " or
// "<-chan ". Every other name is a declared type's, including a generic
// instantiation's, which names its type arguments and so may contain
// spaces, brackets and literals of its own ("Box[interface {}]",
// "Page[string,map[string]int]"), and is preserved in schema output.
func isMechanicalTypeName(name string) bool {
	for _, prefix := range anonymousTypePrefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// anonymousTypePrefixes lists how reflect's names of anonymous types begin.
var anonymousTypePrefixes = []string{"[", "map[", "*", "struct {", "interface {", "func(", "chan ", "<-chan "}
