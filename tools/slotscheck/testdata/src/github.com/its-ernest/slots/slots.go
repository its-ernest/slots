// Package slots is a minimal stub of the real slots package for analysistest.
// It only needs the names and signatures the analyzer recognizes.
package slots

// TaskGroup tracks asynchronous work registered during a pool callback.
type TaskGroup struct{}

// Go registers fn as a tracked task.
func (*TaskGroup) Go(fn func()) {}

// Pool16 is a fixed-capacity pool.
type Pool16[T any] struct{}

// With runs fn with a borrowed slot pointer and its TaskGroup.
func (*Pool16[T]) With(fn func(*T, *TaskGroup)) bool { return true }

// Pool64 is a fixed-capacity pool.
type Pool64[T any] struct{}

// With runs fn with a borrowed slot pointer and its TaskGroup.
func (*Pool64[T]) With(fn func(*T, *TaskGroup)) bool { return true }

// Pool256 is a fixed-capacity pool.
type Pool256[T any] struct{}

// With runs fn with a borrowed slot pointer and its TaskGroup.
func (*Pool256[T]) With(fn func(*T, *TaskGroup)) bool { return true }

// Pool1024 is a fixed-capacity pool.
type Pool1024[T any] struct{}

// With runs fn with a borrowed slot pointer and its TaskGroup.
func (*Pool1024[T]) With(fn func(*T, *TaskGroup)) bool { return true }
