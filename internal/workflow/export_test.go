package workflow

// Internals the tests in package workflow_test use. Those tests need the
// full catalog, which internal/blocks builds and which a test in package
// workflow cannot import.
var (
	ElemOf          = elemOf
	TreeFromJSON    = treeFromJSON
	AssertRoundTrip = assertRoundTrip
	SampleData      = testData
)

// CheckDefault returns the problems in, an input of a step type of c, has
// with its own default.
func CheckDefault(c *Catalog, in Input) Problems {
	v := &validator{c: c, d: &Definition{}}
	v.literal(in.Default, in.Type, in, "default", scope{})
	return v.ps
}
