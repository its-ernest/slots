package escape

import "github.com/its-ernest/slots"

type User struct {
	ID   int
	Name string
	Buf  [4]byte
}

type Holder struct {
	U *User
}

var (
	users         slots.Pool64[User]
	global        *User
	globalPtr     **User
	globalClosure func()
	globalHolder  Holder
	globalMap     map[string]*User
	globalSlice   []byte
	globalIntPtr  *int
	globalString  string
	globalInt     int
	globalCh      = make(chan *User, 1)
)

func safeUse(u *User) {
	u.ID++
}

func copyOf(u *User) []byte {
	out := make([]byte, len(u.Buf))
	copy(out, u.Buf[:])
	return out
}

func store(u *User) {
	global = u // want `pooled object escapes`
}

func returnAlias(u *User) *User {
	return u // want `pooled object escapes.*return value`
}

func returnClosure(u *User) func() {
	return func() { _ = u.ID } // want `pooled object escapes.*return value`
}

func nestedTasks(u *User, tasks *slots.TaskGroup) {
	tasks.Go(func() {
		u.ID++
	})
}

func external(fn func()) {}

func safeExample() {
	var (
		outer       int
		outerHolder Holder
		nested      slots.Pool16[User]
	)
	_ = outerHolder

	users.With(func(u *User, tasks *slots.TaskGroup) {
		u.ID = 1
		u.Name = "safe"
		safeUse(u)

		local := u
		local.ID = 2
		copied := *u
		_ = copied

		outer = u.ID
		globalInt = u.ID
		globalString = u.Name
		globalString = string(u.Buf[:])
		globalString = string(copyOf(u))

		holder := Holder{U: u}
		holder.U.ID = 3
		_ = holder

		m := map[*User]int{u: 1}
		_ = m

		ch := make(chan int, 1)
		ch <- u.ID

		tasks.Go(func() {
			u.ID = 4
			tasks.Go(func() {
				u.ID = 5
			})
		})

		func(x *User) { x.ID = 6 }(u)
		func() { u.ID = 7 }()

		localClosure := func() { u.ID = 8 }
		localClosure()

		nested.With(func(v *User, _ *slots.TaskGroup) {
			v.ID = u.ID
		})
	})
	_ = outer
	_ = outerHolder
}

func unsafeExample() {
	var (
		outer   *User
		localCh = make(chan *User, 1)
	)

	users.With(func(u *User, tasks *slots.TaskGroup) {
		_ = tasks
		var localHolder Holder

		global = u                          // want `pooled object escapes`
		outer = u                           // want `pooled object escapes`
		go func() { u.ID = 1 }()            // want `untracked goroutine`
		localCh <- u                        // want `channel send`
		globalClosure = func() { _ = u.ID } // want `pooled object escapes`

		store(u)
		helper := func(x *User) { global = x } // want `pooled object escapes`
		helper(u)

		alias := u
		global = alias              // want `pooled object escapes`
		globalPtr = &u              // want `pooled object escapes`
		globalHolder = Holder{U: u} // want `pooled object escapes`

		localHolder.U = u
		globalHolder = localHolder // want `pooled object escapes`

		m := map[string]*User{"k": u}
		globalMap = m                        // want `pooled object escapes`
		globalMap = map[string]*User{"k": u} // want `pooled object escapes`

		globalSlice = u.Buf[:]              // want `pooled object escapes`
		globalIntPtr = &u.ID                // want `pooled object escapes`
		globalClosure = func() { _ = u.ID } // want `pooled object escapes`

		external(func() { _ = u.ID }) // want `closure capturing a pooled object`
		f := func() { _ = u.ID }
		go f() // want `untracked goroutine`

		_ = returnAlias(u)
		_ = returnClosure(u)
		nestedTasks(u, tasks)
	})
	_ = outer
	_ = localCh
}

func channelClosure() {
	closureCh := make(chan func(), 1)
	_ = closureCh

	users.With(func(u *User, _ *slots.TaskGroup) {
		closureCh <- func() { _ = u.ID } // want `channel send`
	})
}
