package named

import "github.com/its-ernest/slots"

type Item struct {
	N int
}

var (
	pool  slots.Pool16[Item]
	saved *Item
)

func safeCallback(it *Item, tasks *slots.TaskGroup) {
	it.N = 1
	tasks.Go(func() {
		it.N = 2
	})
}

func badCallback(it *Item, tasks *slots.TaskGroup) {
	tasks.Go(func() {
		it.N = 3
	})
	saved = it // want `pooled object escapes`
}

var callbackVar = func(it *Item, tasks *slots.TaskGroup) {
	tasks.Go(func() {
		it.N = 4
	})
	saved = it // want `pooled object escapes`
}

type Service struct{}

func (Service) safeMethod(it *Item, tasks *slots.TaskGroup) {
	it.N = 5
	tasks.Go(func() {
		it.N = 6
	})
}

func (Service) badMethod(it *Item, tasks *slots.TaskGroup) {
	tasks.Go(func() {
		it.N = 7
	})
	saved = it // want `pooled object escapes`
}

func run(s Service) {
	pool.With(safeCallback)
	pool.With(badCallback)
	pool.With(s.safeMethod)
	pool.With(s.badMethod)
	pool.With(callbackVar)
}
