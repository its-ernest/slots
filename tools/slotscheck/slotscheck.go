// Package slotscheck defines a go/analysis analyzer that reports pooled
// objects which may escape or be used outside the lifetime of their With
// callback.
//
// The analyzer is intentionally conservative and syntactic. It protects the
// hot path by staying out of the library entirely: slots has no runtime
// inspection, and this checker runs only at development time.
package slotscheck

import (
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/analysis"
)

const slotsPath = "github.com/its-ernest/slots"

// Analyzer reports pooled objects that may escape their slots.With callback.
//
// It warns about a pooled pointer (or a pointer into its slot storage):
//   - used by a goroutine not started through TaskGroup.Go;
//   - stored in a global, an outer variable, a struct field, a slice, a map,
//     or another container that outlives the callback;
//   - sent on a channel;
//   - captured by a closure that is stored, sent, or passed to a call that may
//     retain or run it asynchronously.
//
// It also follows pointers passed to local functions and methods so that
// storage or goroutine mistakes inside synchronous helpers are reported.
//
// Limitations: the analyzer cannot follow pointers through reflection,
// unsafe, interfaces that cross package boundaries, or arbitrary external
// functions. It does not attempt to prove that a pooled object is used safely;
// it reports the contexts where lifetime violations commonly happen.
var Analyzer = &analysis.Analyzer{
	Name: "slotscheck",
	Doc: `slotscheck reports pooled objects that may escape or be used outside
their slots.With callback lifetime.

It warns when a pointer into a pooled slot is captured by an untracked
goroutine, stored where it outlives the callback (globals, outer variables,
fields, containers), sent on a channel, or captured by a closure that is
passed on to code which may retain it.

Use TaskGroup.Go for asynchronous work, copy the data you need out of the
slot, or keep the pointer inside the callback.`,
	Run: run,
}

type analyzer struct {
	pass *analysis.Pass

	funcs   map[*types.Func]*ast.FuncDecl
	litVars map[*types.Var]*ast.FuncLit

	reported map[token.Pos]bool
	active   map[string]bool
	done     map[string]bool
}

func run(pass *analysis.Pass) (any, error) {
	a := &analyzer{
		pass:     pass,
		funcs:    make(map[*types.Func]*ast.FuncDecl),
		litVars:  make(map[*types.Var]*ast.FuncLit),
		reported: make(map[token.Pos]bool),
		active:   make(map[string]bool),
		done:     make(map[string]bool),
	}
	a.index()

	for _, file := range pass.Files {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if cb, ok := a.withCallback(call); ok {
				a.analyzeCallback(cb)
			}
			return true
		})
	}
	return nil, nil
}

// index records locally declared functions and function literals stored in
// variables, so callbacks and synchronous helpers can be followed.
func (a *analyzer) index() {
	for _, file := range a.pass.Files {
		for _, decl := range file.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			if fn, ok := a.pass.TypesInfo.Defs[fd.Name].(*types.Func); ok {
				a.funcs[fn.Origin()] = fd
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.ValueSpec:
				for i, name := range n.Names {
					if i >= len(n.Values) {
						break
					}
					lit, ok := unparen(n.Values[i]).(*ast.FuncLit)
					if !ok {
						continue
					}
					if v, ok := a.pass.TypesInfo.Defs[name].(*types.Var); ok {
						a.litVars[v] = lit
					}
				}
			case *ast.AssignStmt:
				if n.Tok != token.DEFINE {
					return true
				}
				for i, lhs := range n.Lhs {
					if i >= len(n.Rhs) {
						break
					}
					lit, ok := unparen(n.Rhs[i]).(*ast.FuncLit)
					if !ok {
						continue
					}
					id, ok := unparen(lhs).(*ast.Ident)
					if !ok {
						continue
					}
					if v, ok := a.pass.TypesInfo.Defs[id].(*types.Var); ok {
						a.litVars[v] = lit
					}
				}
			}
			return true
		})
	}
}

// withCallback returns the callback body of a call to PoolN.With, when the
// callback is a function literal or a locally declared function/function
// variable. Unknown callbacks are skipped.
func (a *analyzer) withCallback(call *ast.CallExpr) (ast.Node, bool) {
	if !a.isPoolWithCall(call) {
		return nil, false
	}
	argIdx := 0
	if sel, ok := unparen(call.Fun).(*ast.SelectorExpr); ok {
		if selection := a.pass.TypesInfo.Selections[sel]; selection != nil && selection.Kind() == types.MethodExpr {
			argIdx = 1 // method expression: With(pool, callback)
		}
	}
	if len(call.Args) <= argIdx {
		return nil, false
	}
	switch arg := unparen(call.Args[argIdx]).(type) {
	case *ast.FuncLit:
		return arg, true
	case *ast.Ident:
		switch obj := a.pass.TypesInfo.Uses[arg].(type) {
		case *types.Func:
			if decl := a.funcs[obj.Origin()]; decl != nil {
				return decl, true
			}
		case *types.Var:
			if lit := a.litVars[obj]; lit != nil {
				return lit, true
			}
		}
	case *ast.SelectorExpr:
		var fn *types.Func
		if selection := a.pass.TypesInfo.Selections[arg]; selection != nil {
			fn, _ = selection.Obj().(*types.Func)
		} else if f, ok := a.pass.TypesInfo.Uses[arg.Sel].(*types.Func); ok {
			fn = f
		}
		if fn != nil {
			if decl := a.funcs[fn.Origin()]; decl != nil {
				return decl, true
			}
		}
	}
	return nil, false
}

// isPoolWithCall reports whether call invokes With on a slots pool type.
func (a *analyzer) isPoolWithCall(call *ast.CallExpr) bool {
	sel, ok := unparen(call.Fun).(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "With" {
		return false
	}
	selection := a.pass.TypesInfo.Selections[sel]
	if selection == nil {
		return false
	}
	fn, ok := selection.Obj().(*types.Func)
	if !ok || fn.Name() != "With" {
		return false
	}
	return isSlotsType(selection.Recv(), "Pool16", "Pool64", "Pool256", "Pool1024")
}

// isTaskGroupGoCall reports whether call is a call to TaskGroup.Go.
func (a *analyzer) isTaskGroupGoCall(call *ast.CallExpr) bool {
	sel, ok := unparen(call.Fun).(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Go" {
		return false
	}
	selection := a.pass.TypesInfo.Selections[sel]
	if selection == nil {
		return false
	}
	fn, ok := selection.Obj().(*types.Func)
	if !ok || fn.Name() != "Go" || fn.Pkg() == nil || fn.Pkg().Path() != slotsPath {
		return false
	}
	return isSlotsType(selection.Recv(), "TaskGroup")
}

// isSlotsType reports whether t (possibly a pointer/alias/instantiation) names
// one of the given types from the slots package.
func isSlotsType(t types.Type, names ...string) bool {
	t = types.Unalias(t)
	if p, ok := t.(*types.Pointer); ok {
		t = types.Unalias(p.Elem())
	}
	named, ok := t.(*types.Named)
	if !ok {
		return false
	}
	obj := named.Obj()
	if obj == nil || obj.Pkg() == nil || obj.Pkg().Path() != slotsPath {
		return false
	}
	for _, name := range names {
		if obj.Name() == name {
			return true
		}
	}
	return false
}

// firstParam returns the first parameter variable of a function or callback
// signature, or nil when there is none.
func firstParam(t types.Type) *types.Var {
	if t == nil {
		return nil
	}
	sig, ok := t.Underlying().(*types.Signature)
	if !ok || sig.Params().Len() == 0 {
		return nil
	}
	return sig.Params().At(0)
}

// declParams returns the receiver (if any) followed by parameters of decl's
// declared signature. The declaration's own objects are used so they match
// identifiers inside the body (important for generic functions).
func (a *analyzer) declParams(decl *ast.FuncDecl) []*types.Var {
	fn, ok := a.pass.TypesInfo.Defs[decl.Name].(*types.Func)
	if !ok {
		return nil
	}
	sig, ok := fn.Type().(*types.Signature)
	if !ok {
		return nil
	}
	vars := make([]*types.Var, 0, sig.Params().Len()+1)
	if sig.Recv() != nil {
		vars = append(vars, sig.Recv())
	}
	for i := 0; i < sig.Params().Len(); i++ {
		vars = append(vars, sig.Params().At(i))
	}
	return vars
}

func unparen(e ast.Expr) ast.Expr {
	for {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}

func isBlankIdent(e ast.Expr) bool {
	id, ok := unparen(e).(*ast.Ident)
	return ok && id.Name == "_"
}
