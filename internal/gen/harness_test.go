package gen_test

import (
	"context"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"sort"
	"strings"
	"testing"

	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"

	"github.com/kchymet/grpc-action-generator/internal/gen"
)

// runGenerator compiles the given proto sources fully in-process (no protoc, no
// network — bufbuild/protocompile) and runs protoc-gen-go-action over the named
// target files, returning a map of generated filename -> Go source.
//
// This is the hermetic substrate for the generator compatibility tests: feed it
// proto shapes, assert properties of what the generator emits.
func runGenerator(t *testing.T, sources map[string]string, targets ...string) map[string]string {
	t.Helper()

	comp := protocompile.Compiler{
		Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{
			Accessor: protocompile.SourceAccessorFromMap(sources),
		}),
	}
	compiled, err := comp.Compile(context.Background(), targets...)
	if err != nil {
		t.Fatalf("compile protos: %v", err)
	}

	// Build the CodeGeneratorRequest: every file (targets + transitive deps),
	// dependencies first, deduped by path.
	var protos []*descriptorpb.FileDescriptorProto
	seen := map[string]bool{}
	var add func(fd protoreflect.FileDescriptor)
	add = func(fd protoreflect.FileDescriptor) {
		if seen[fd.Path()] {
			return
		}
		seen[fd.Path()] = true
		imports := fd.Imports()
		for i := 0; i < imports.Len(); i++ {
			add(imports.Get(i).FileDescriptor)
		}
		protos = append(protos, protodesc.ToFileDescriptorProto(fd))
	}
	for _, f := range compiled {
		add(f)
	}

	req := &pluginpb.CodeGeneratorRequest{
		FileToGenerate: targets,
		Parameter:      proto.String("paths=source_relative"),
		ProtoFile:      protos,
		CompilerVersion: &pluginpb.Version{
			Major: proto.Int32(5), Minor: proto.Int32(29), Patch: proto.Int32(0),
		},
	}
	plugin, err := protogen.Options{}.New(req)
	if err != nil {
		t.Fatalf("protogen.New: %v", err)
	}
	if err := gen.Generate(plugin); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	resp := plugin.Response()
	if e := resp.GetError(); e != "" {
		t.Fatalf("generator reported error: %s", e)
	}

	out := make(map[string]string)
	for _, f := range resp.GetFile() {
		out[f.GetName()] = f.GetContent()
	}
	return out
}

// parseGo parses generated source and fails the test if it is not valid Go.
// Parsing is the hermetic stand-in for "it compiles" at the syntax level.
func parseGo(t *testing.T, name, src string) (*token.FileSet, *ast.File) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.AllErrors)
	if err != nil {
		t.Fatalf("generated %s is not valid Go: %v\n--- source ---\n%s", name, err, src)
	}
	return fset, f
}

// exportedAPI returns the set of public declarations the generator emitted, each
// as a normalized signature string. It captures exactly the surface a user app
// can depend on:
//   - exported package-level funcs:           "func Name(params) results"
//   - exported methods on exported receivers:  "method (Recv) Name(params) results"
//   - exported type declarations:              "type Name <underlying>"
//   - exported interface methods:              "iface Name.Method(params) results"
//
// Unexported decls (the dispatcher, its methods, unbound(), init()) are excluded
// — they are not part of the compatibility contract.
func exportedAPI(t *testing.T, src string) map[string]bool {
	t.Helper()
	fset, file := parseGo(t, "api.go", src)
	api := make(map[string]bool)

	sig := func(node ast.Node) string {
		var b strings.Builder
		_ = printer.Fprint(&b, fset, node)
		return strings.Join(strings.Fields(b.String()), " ")
	}

	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if !d.Name.IsExported() {
				continue
			}
			ft := &ast.FuncDecl{Name: d.Name, Type: d.Type} // drop body/doc/recv detail
			if d.Recv == nil {
				api["func "+sig(ft)] = true
				continue
			}
			recv := sig(d.Recv.List[0].Type)
			if !exportedRecv(recv) {
				continue // method on an unexported type → not public API
			}
			api["method ("+recv+") "+sig(ft)] = true
		case *ast.GenDecl:
			if d.Tok != token.TYPE {
				continue
			}
			for _, s := range d.Specs {
				ts := s.(*ast.TypeSpec)
				if !ts.Name.IsExported() {
					continue
				}
				api["type "+ts.Name.Name+" "+sig(ts.Type)] = true
				if iface, ok := ts.Type.(*ast.InterfaceType); ok {
					for _, m := range iface.Methods.List {
						for _, n := range m.Names {
							if n.IsExported() {
								api["iface "+ts.Name.Name+"."+n.Name+" "+sig(m.Type)] = true
							}
						}
					}
				}
			}
		}
	}
	return api
}

// exportedRecv reports whether a printed receiver type (e.g. "*UserServiceBuilder"
// or "userServiceDispatcher") names an exported type.
func exportedRecv(recv string) bool {
	recv = strings.TrimPrefix(recv, "*")
	if recv == "" {
		return false
	}
	return recv[0] >= 'A' && recv[0] <= 'Z'
}

// assertSubset fails the test if any member of want is missing from got, listing
// every gap. Used to prove a generated API is a backward-compatible superset.
func assertSubset(t *testing.T, want, got map[string]bool, ctx string) {
	t.Helper()
	var missing []string
	for k := range want {
		if !got[k] {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Fatalf("%s: %d declaration(s) dropped from the generated API (backward-incompatible):\n  %s",
			ctx, len(missing), strings.Join(missing, "\n  "))
	}
}

// onlyFile returns the single generated source, failing if there is not exactly
// one generated file.
func onlyFile(t *testing.T, files map[string]string) string {
	t.Helper()
	if len(files) != 1 {
		names := make([]string, 0, len(files))
		for n := range files {
			names = append(names, n)
		}
		sort.Strings(names)
		t.Fatalf("expected exactly 1 generated file, got %d: %v", len(files), names)
	}
	for _, src := range files {
		return src
	}
	return ""
}
