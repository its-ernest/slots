package slotscheck

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"sort"
	"strings"
)

// taintKind describes what a tracked variable/expression may reference.
type taintKind uint8

const (
	// taintSlotPtr: a pointer into (or to a subobject of) a pooled slot.
	taintSlotPtr taintKind = 1 << iota
	// taintContainer: a value (struct, slice, map, pointer-to-container,
	// closure, ...) that holds a pointer into a slot.
	taintContainer
)

type scope struct {
	a        *analyzer
	funcNode ast.Node
	body     *ast.BlockStmt
	// safeRoots are function nodes whose local variables are valid storage
	// during the callback's lifetime. Assigning a pooled pointer to one of
	// these is not an escape; assigning to anything outside is.
	safeRoots []ast.Node
	tainted   map[*types.Var]taintKind
	seenLits  map[*ast.FuncLit]bool
}

func (a *analyzer) analyzeCallback(n ast.Node) {
	var (
		funcNode ast.Node
		body     *ast.BlockStmt
		first    *types.Var
	)
	switch x := n.(type) {
	case *ast.FuncLit:
		funcNode, body = x, x.Body
		first = firstParam(a.pass.TypesInfo.TypeOf(x))
	case *ast.FuncDecl:
		if x.Body == nil {
			return
		}
		funcNode, body = x, x.Body
		vars := a.declParams(x)
		idx := 0
		if x.Recv != nil {
			idx = 1 // the callback is the first parameter after the receiver
		}
		if len(vars) > idx {
			first = vars[idx]
		}
	}
	if body == nil {
		return
	}
	captured := map[*types.Var]taintKind{}
	if first != nil {
		captured[first] = taintSlotPtr
	}
	a.runScope(funcNode, body, nil, captured, []ast.Node{funcNode})
}

func (a *analyzer) analyzeClosureWith(parent *scope, lit *ast.FuncLit, params map[*types.Var]taintKind) {
	captured := make(map[*types.Var]taintKind, len(parent.tainted))
	for v, k := range parent.tainted {
		captured[v] = k
	}
	safe := make([]ast.Node, 0, len(parent.safeRoots)+1)
	safe = append(safe, parent.safeRoots...)
	safe = append(safe, lit)
	a.runScope(lit, lit.Body, params, captured, safe)
}

func (a *analyzer) analyzeFuncDecl(decl *ast.FuncDecl, kinds map[int]taintKind) {
	if decl.Body == nil || len(kinds) == 0 {
		return
	}
	key := funcKey(decl, kinds)
	if a.done[key] || a.active[key] {
		return
	}
	a.active[key] = true
	defer func() {
		delete(a.active, key)
		a.done[key] = true
	}()

	vars := a.declParams(decl)
	params := make(map[*types.Var]taintKind, len(kinds))
	for idx, k := range kinds {
		if k == 0 || idx < 0 || idx >= len(vars) {
			continue
		}
		params[vars[idx]] |= k
	}
	a.runScope(decl, decl.Body, params, nil, []ast.Node{decl})
}

func funcKey(decl *ast.FuncDecl, kinds map[int]taintKind) string {
	idxs := make([]int, 0, len(kinds))
	for i := range kinds {
		idxs = append(idxs, i)
	}
	sort.Ints(idxs)
	var b strings.Builder
	fmt.Fprintf(&b, "%d|", decl.Pos())
	for _, i := range idxs {
		fmt.Fprintf(&b, "%d=%d,", i, kinds[i])
	}
	return b.String()
}

func (a *analyzer) runScope(funcNode ast.Node, body *ast.BlockStmt, params, captured map[*types.Var]taintKind, safeRoots []ast.Node) {
	s := &scope{
		a:         a,
		funcNode:  funcNode,
		body:      body,
		safeRoots: safeRoots,
		tainted:   make(map[*types.Var]taintKind, len(captured)+len(params)),
		seenLits:  make(map[*ast.FuncLit]bool),
	}
	for v, k := range captured {
		s.tainted[v] |= k
	}
	for v, k := range params {
		s.tainted[v] |= k
	}
	s.collectTaints()
	s.checkEscapes()
}

func (s *scope) report(pos token.Pos, msg string) {
	if pos == token.NoPos || s.a.reported[pos] {
		return
	}
	s.a.reported[pos] = true
	s.a.pass.Reportf(pos, "%s", msg)
}

// isSafeVar reports whether v is declared inside one of the function scopes
// that remain alive for the duration of the With callback.
func (s *scope) isSafeVar(v *types.Var) bool {
	if v == nil {
		return false
	}
	pos := v.Pos()
	if !pos.IsValid() {
		return false
	}
	for _, n := range s.safeRoots {
		if pos >= n.Pos() && pos <= n.End() {
			return true
		}
	}
	return false
}

// collectTaints performs a small flow-insensitive fixed point over
// assignments in the current function body (excluding nested function literal
// bodies, which are handled as their own scopes).
func (s *scope) collectTaints() {
	for iter := 0; iter < 100; iter++ {
		changed := false
		ast.Inspect(s.body, func(n ast.Node) bool {
			switch st := n.(type) {
			case *ast.FuncLit:
				return false
			case *ast.AssignStmt:
				s.propagateAssign(st.Lhs, st.Rhs, &changed)
			case *ast.ValueSpec:
				lhs := make([]ast.Expr, len(st.Names))
				for i, name := range st.Names {
					lhs[i] = name
				}
				s.propagateAssign(lhs, st.Values, &changed)
			case *ast.RangeStmt:
				if st.X != nil && s.taintOfExpr(st.X) != 0 {
					if st.Key != nil {
						s.markLocal(st.Key, taintContainer, &changed)
					}
					if st.Value != nil {
						s.markLocal(st.Value, taintContainer, &changed)
					}
				}
			}
			return true
		})
		if !changed {
			return
		}
	}
}

func (s *scope) propagateAssign(lhs, rhs []ast.Expr, changed *bool) {
	if len(rhs) == 0 || len(lhs) == 0 {
		return
	}
	if len(rhs) == len(lhs) {
		for i := range lhs {
			k := s.taintOfExpr(rhs[i])
			if k != 0 {
				s.markLocal(lhs[i], k, changed)
			}
		}
		return
	}
	if len(rhs) == 1 {
		if k := s.taintOfExpr(rhs[0]); k != 0 {
			for _, l := range lhs {
				s.markLocal(l, taintContainer, changed)
			}
		}
	}
}

func (s *scope) markLocal(dst ast.Expr, k taintKind, changed *bool) {
	dst = unparen(dst)
	if isBlankIdent(dst) || s.isSlotPath(dst) {
		return
	}
	root := s.rootVar(dst)
	if root == nil || !s.isSafeVar(root) {
		return
	}
	kind := k
	if _, ok := dst.(*ast.Ident); !ok {
		kind = taintContainer
	}
	if s.tainted[root]&kind != kind {
		s.tainted[root] |= kind
		*changed = true
	}
}

// rootVar returns the variable whose storage is written by an assignment
// target such as x, x.f, x[i], *p, or pkg.Global.
func (s *scope) rootVar(e ast.Expr) *types.Var {
	switch e := unparen(e).(type) {
	case *ast.Ident:
		return s.a.identVar(e)
	case *ast.SelectorExpr:
		if id, ok := unparen(e.X).(*ast.Ident); ok {
			if _, isPkg := s.a.pass.TypesInfo.Uses[id].(*types.PkgName); isPkg {
				if v, ok := s.a.pass.TypesInfo.Uses[e.Sel].(*types.Var); ok {
					return v
				}
			}
		}
		return s.rootVar(e.X)
	case *ast.IndexExpr:
		return s.rootVar(e.X)
	case *ast.StarExpr:
		return s.rootVar(e.X)
	case *ast.ParenExpr:
		return s.rootVar(e.X)
	}
	return nil
}

// isSlotPath reports whether e denotes the pooled object or a subobject of the
// slot itself (x, *x, x.Field, x.Arr[i], &x.Field, x.Arr[:], ...). Taking an
// address of such a path or writing to it does not by itself escape the slot;
// publishing the resulting pointer does.
func (s *scope) isSlotPath(e ast.Expr) bool {
	switch e := unparen(e).(type) {
	case *ast.Ident:
		v := s.a.identVar(e)
		return v != nil && s.tainted[v]&taintSlotPtr != 0
	case *ast.SelectorExpr:
		return s.isSlotPath(e.X)
	case *ast.IndexExpr:
		return s.isSlotPath(e.X)
	case *ast.SliceExpr:
		return s.isSlotPath(e.X)
	case *ast.StarExpr:
		return s.isSlotPath(e.X)
	case *ast.UnaryExpr:
		if e.Op == token.AND || e.Op == token.MUL {
			return s.isSlotPath(e.X)
		}
	case *ast.ParenExpr:
		return s.isSlotPath(e.X)
	}
	return false
}

// taintOfExpr returns the kind of pooled reference carried by e, or 0 when e
// is a plain value that is safe to copy out. Copies of field values (strings,
// slices, scalars, pointer values stored in fields) are not slot aliases; only
// the pooled pointer itself, addresses/slices into the slot, and containers
// that hold them are tracked.
func (s *scope) taintOfExpr(e ast.Expr) taintKind {
	switch e := unparen(e).(type) {
	case *ast.Ident:
		v := s.a.identVar(e)
		if v == nil {
			return 0
		}
		return s.tainted[v]
	case *ast.FuncLit:
		if s.funcLitCapturesPool(e) {
			return taintContainer
		}
		return 0
	case *ast.UnaryExpr:
		switch e.Op {
		case token.AND:
			if s.isSlotPath(e.X) {
				return taintSlotPtr
			}
			if s.taintOfExpr(e.X) != 0 {
				return taintContainer
			}
		case token.MUL:
			if s.isSlotPath(e) {
				return 0 // value copy out of the slot
			}
			if s.taintOfExpr(e.X)&taintContainer != 0 {
				return taintContainer
			}
		}
	case *ast.SliceExpr:
		if s.taintOfExpr(e.X)&taintSlotPtr != 0 {
			return taintSlotPtr
		}
		if _, ok := s.a.typeOf(e.X).Underlying().(*types.Array); ok && s.isSlotPath(e.X) {
			return taintSlotPtr
		}
		if s.taintOfExpr(e.X)&taintContainer != 0 {
			return taintContainer
		}
	case *ast.SelectorExpr:
		if s.isSlotPath(e) {
			return 0
		}
		if s.taintOfExpr(e.X)&taintContainer != 0 {
			return s.refTaint(s.a.typeOf(e))
		}
	case *ast.IndexExpr:
		if s.isSlotPath(e) {
			return 0
		}
		if s.taintOfExpr(e.X)&taintContainer != 0 {
			return s.refTaint(s.a.typeOf(e))
		}
	case *ast.StarExpr:
		if s.isSlotPath(e) {
			return 0
		}
		if s.taintOfExpr(e.X)&taintContainer != 0 {
			return taintContainer
		}
	case *ast.TypeAssertExpr:
		if k := s.taintOfExpr(e.X); k != 0 {
			return s.refTaint(s.a.typeOf(e))
		}
	case *ast.CompositeLit:
		for _, elt := range e.Elts {
			if kv, ok := elt.(*ast.KeyValueExpr); ok {
				elt = kv.Value
			}
			if s.taintOfExpr(elt) != 0 {
				return taintContainer
			}
		}
	case *ast.CallExpr:
		if tv, ok := s.a.pass.TypesInfo.Types[e.Fun]; ok && tv.IsType() {
			if len(e.Args) == 1 {
				k := s.taintOfExpr(e.Args[0])
				if k == 0 {
					return 0
				}
				// A conversion to a type that cannot reference the slot
				// copies the value out; one that can keeps the taint.
				if typeMayHoldPointer(s.a.typeOf(e)) {
					return k
				}
				return 0
			}
			return 0
		}
		if s.isBuiltin(e.Fun, "append") {
			for _, arg := range e.Args {
				if s.taintOfExpr(arg) != 0 {
					return taintContainer
				}
			}
		}
	}
	return 0
}

func (s *scope) refTaint(t types.Type) taintKind {
	if isPointerType(t) {
		return taintSlotPtr
	}
	switch t.Underlying().(type) {
	case *types.Signature, *types.Slice, *types.Map, *types.Chan, *types.Interface, *types.Struct:
		return taintContainer
	}
	return 0
}

func isPointerType(t types.Type) bool {
	if t == nil {
		return false
	}
	_, ok := t.Underlying().(*types.Pointer)
	return ok
}

// typeMayHoldPointer reports whether a value of type t can reference memory
// outside itself through a Go pointer. Strings are excluded: copying a string
// value does not alias the slot storage it was produced from.
func typeMayHoldPointer(t types.Type) bool {
	return typeMayHoldPointerSeen(t, map[types.Type]bool{})
}

func typeMayHoldPointerSeen(t types.Type, seen map[types.Type]bool) bool {
	if t == nil {
		return false
	}
	t = types.Unalias(t)
	if seen[t] {
		return false
	}
	seen[t] = true
	switch u := t.Underlying().(type) {
	case *types.Basic:
		return u.Kind() == types.UnsafePointer
	case *types.Pointer, *types.Slice, *types.Map, *types.Chan, *types.Signature, *types.Interface:
		return true
	case *types.Array:
		return typeMayHoldPointerSeen(u.Elem(), seen)
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if typeMayHoldPointerSeen(u.Field(i).Type(), seen) {
				return true
			}
		}
	}
	return false
}

func isFuncType(t types.Type) bool {
	if t == nil {
		return false
	}
	_, ok := t.Underlying().(*types.Signature)
	return ok
}

func (s *scope) isBuiltin(fun ast.Expr, name string) bool {
	id, ok := unparen(fun).(*ast.Ident)
	if !ok {
		return false
	}
	b, ok := s.a.pass.TypesInfo.Uses[id].(*types.Builtin)
	return ok && b.Name() == name
}

// funcLitCapturesPool reports whether a function literal references any
// tracked pooled variable from the enclosing scope. Local declarations inside
// the literal resolve to their own objects and are not counted.
func (s *scope) funcLitCapturesPool(lit *ast.FuncLit) bool {
	found := false
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		if found {
			return false
		}
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		if v := s.a.identVar(id); v != nil && s.tainted[v] != 0 {
			found = true
			return false
		}
		return true
	})
	return found
}

func (s *scope) checkEscapes() {
	ast.Inspect(s.body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			if s.seenLits[n] {
				return false
			}
			s.seenLits[n] = true
			s.a.analyzeClosureWith(s, n, nil)
			return false
		case *ast.GoStmt:
			if s.exprUsesTainted(n) {
				s.report(n.Pos(), "pooled object may be used in an untracked goroutine; use tasks.Go() so With waits before reclaiming the slot")
			}
			s.markLitsSeen(n)
			return false
		case *ast.SendStmt:
			if s.taintOfExpr(n.Value) != 0 {
				s.report(n.Value.Pos(), "pooled object escapes through a channel send; copy the required data first or use tasks.Go()")
			}
			s.markLitsSeen(n)
			return false
		case *ast.AssignStmt:
			s.checkAssign(n.Lhs, n.Rhs)
		case *ast.ReturnStmt:
			for _, res := range n.Results {
				if s.taintOfExpr(res) != 0 {
					s.report(res.Pos(), "pooled object escapes the With callback through a return value; copy the required data first or use tasks.Go()")
				}
			}
		case *ast.CallExpr:
			s.checkCall(n)
		}
		return true
	})
}

func (s *scope) markLitsSeen(n ast.Node) {
	ast.Inspect(n, func(n ast.Node) bool {
		if lit, ok := n.(*ast.FuncLit); ok {
			s.seenLits[lit] = true
		}
		return true
	})
}

func (s *scope) exprUsesTainted(n ast.Node) bool {
	found := false
	ast.Inspect(n, func(n ast.Node) bool {
		if found {
			return false
		}
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		if v := s.a.identVar(id); v != nil && s.tainted[v] != 0 {
			found = true
			return false
		}
		return true
	})
	return found
}

func (s *scope) checkAssign(lhs, rhs []ast.Expr) {
	if len(rhs) == 0 || len(lhs) == 0 {
		return
	}
	if len(rhs) == len(lhs) {
		for i := range lhs {
			if s.taintOfExpr(rhs[i]) != 0 {
				s.checkDestination(lhs[i])
			}
		}
		return
	}
	if len(rhs) == 1 && s.taintOfExpr(rhs[0]) != 0 {
		for _, l := range lhs {
			s.checkDestination(l)
		}
	}
}

func (s *scope) checkDestination(dst ast.Expr) {
	dst = unparen(dst)
	if isBlankIdent(dst) || s.isSlotPath(dst) {
		return
	}
	root := s.rootVar(dst)
	if root == nil || s.isSafeVar(root) {
		return
	}
	s.report(dst.Pos(), fmt.Sprintf("pooled object escapes the With callback into %s; copy the required data first or use tasks.Go() for asynchronous work", root.Name()))
}

func (s *scope) checkCall(call *ast.CallExpr) {
	if s.a.isTaskGroupGoCall(call) {
		for _, arg := range call.Args {
			if lit, ok := unparen(arg).(*ast.FuncLit); ok {
				s.seenLits[lit] = true
				s.a.analyzeClosureWith(s, lit, nil)
			}
		}
		return
	}
	if s.a.isPoolWithCall(call) {
		// A nested With is synchronous with respect to this callback; its own
		// callback is analyzed as a separate root.
		return
	}

	if lit, ok := unparen(call.Fun).(*ast.FuncLit); ok {
		s.seenLits[lit] = true
		var params map[*types.Var]taintKind
		if sig, ok := s.a.typeOf(lit).Underlying().(*types.Signature); ok {
			params = s.argParamTaints(sig, call.Args)
		}
		s.a.analyzeClosureWith(s, lit, params)
		return
	}

	for _, arg := range call.Args {
		arg = unparen(arg)
		if isFuncType(s.a.typeOf(arg)) && s.taintOfExpr(arg) != 0 {
			s.report(arg.Pos(), fmt.Sprintf("closure capturing a pooled object is passed to %s; ensure the callee does not retain it or run it outside the callback", calleeName(call.Fun)))
		}
	}
	s.analyzeCallee(call)
}

func (s *scope) argParamTaints(sig *types.Signature, args []ast.Expr) map[*types.Var]taintKind {
	out := map[*types.Var]taintKind{}
	params := sig.Params()
	for i, arg := range args {
		k := s.taintOfExpr(arg)
		if k == 0 {
			continue
		}
		idx := i
		if sig.Variadic() && params.Len() > 0 && idx >= params.Len()-1 {
			idx = params.Len() - 1
		}
		if idx < params.Len() {
			out[params.At(idx)] |= k
		}
	}
	return out
}

// analyzeCallee follows direct calls to functions and methods declared in the
// package, propagating pooled taint into their parameters.
func (s *scope) analyzeCallee(call *ast.CallExpr) {
	var (
		fn        *types.Func
		selection *types.Selection
	)
	switch fun := unparen(call.Fun).(type) {
	case *ast.Ident:
		switch obj := s.a.pass.TypesInfo.Uses[fun].(type) {
		case *types.Func:
			fn = obj
		case *types.Var:
			if lit := s.a.litVars[obj]; lit != nil {
				s.seenLits[lit] = true
				var params map[*types.Var]taintKind
				if sig, ok := s.a.typeOf(lit).Underlying().(*types.Signature); ok {
					params = s.argParamTaints(sig, call.Args)
				}
				s.a.analyzeClosureWith(s, lit, params)
				return
			}
		}
	case *ast.SelectorExpr:
		if sel := s.a.pass.TypesInfo.Selections[fun]; sel != nil {
			selection = sel
			if f, ok := sel.Obj().(*types.Func); ok {
				fn = f
			}
		} else if f, ok := s.a.pass.TypesInfo.Uses[fun.Sel].(*types.Func); ok {
			fn = f
		}
	}
	if fn == nil {
		return
	}
	decl := s.a.funcs[fn.Origin()]
	if decl == nil {
		return
	}
	sig, ok := fn.Type().(*types.Signature)
	if !ok {
		return
	}

	kinds := map[int]taintKind{}
	base := 0
	if sig.Recv() != nil {
		base = 1
		var recvExpr ast.Expr
		var args []ast.Expr
		switch {
		case selection != nil && selection.Kind() == types.MethodExpr:
			if len(call.Args) > 0 {
				recvExpr, args = call.Args[0], call.Args[1:]
			}
		case selection != nil:
			if sel, ok := unparen(call.Fun).(*ast.SelectorExpr); ok {
				recvExpr, args = sel.X, call.Args
			}
		}
		if recvExpr == nil {
			return
		}
		if k := s.taintOfExpr(recvExpr); k != 0 {
			kinds[0] |= k
		}
		sp := sig.Params()
		for i, arg := range args {
			k := s.taintOfExpr(arg)
			if k == 0 {
				continue
			}
			idx := i
			if sig.Variadic() && sp.Len() > 0 && idx >= sp.Len()-1 {
				idx = sp.Len() - 1
			}
			kinds[base+idx] |= k
		}
	} else {
		sig2 := sig
		sp := sig2.Params()
		for i, arg := range call.Args {
			k := s.taintOfExpr(arg)
			if k == 0 {
				continue
			}
			idx := i
			if sig2.Variadic() && sp.Len() > 0 && idx >= sp.Len()-1 {
				idx = sp.Len() - 1
			}
			kinds[idx] |= k
		}
	}
	if len(kinds) > 0 {
		s.a.analyzeFuncDecl(decl, kinds)
	}
}

func calleeName(e ast.Expr) string {
	e = unparen(e)
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return calleeName(x.X) + "." + x.Sel.Name
	case *ast.IndexExpr:
		return calleeName(x.X)
	case *ast.IndexListExpr:
		return calleeName(x.X)
	case *ast.FuncLit:
		return "function literal"
	}
	return "call"
}

func (a *analyzer) identVar(id *ast.Ident) *types.Var {
	if id == nil {
		return nil
	}
	if v, ok := a.pass.TypesInfo.Uses[id].(*types.Var); ok {
		return v
	}
	if v, ok := a.pass.TypesInfo.Defs[id].(*types.Var); ok {
		return v
	}
	return nil
}

func (a *analyzer) typeOf(e ast.Expr) types.Type {
	t := a.pass.TypesInfo.TypeOf(e)
	if t == nil {
		return types.Typ[types.Invalid]
	}
	return t
}
