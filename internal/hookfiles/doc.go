// Package hookfiles holds go-sql's hooks folder to the one hook it has, pre-push, and the file that
// hook has run, pre-push-tier. task hooks installs
// origin/main's hooks/ in the clone's git dir and points core.hooksPath there, so every hook on main
// runs in each armed clone. A clone whose core.hooksPath is the tracked hooks/ instead runs each hook
// it finds there from the tree that is checked out. There a branch that adds hooks/post-checkout,
// post-merge, post-rewrite or pre-commit would run its code in the clone of whoever checks it out,
// merges it or rebases it. So the tests list the folder as the checkout has it and want exactly
// those two, regular files: any other entry, a dotfile, a folder or a link among them, is red, and so
// is either of the two that is not a regular file or is gone. On Linux and macOS they also run a copy
// of each against a stand-in hatch. go test ./... runs them on CI, which keeps a
// pull request that adds a hook off main. They make no checkout safe: the same pull request can
// change or delete these tests and be green, and a checkout made before CI ends runs the hook
// anyway. So a branch's hooks/ diff is read before it is checked out, merged or rebased, or it is
// checked out only in a clone whose core.hooksPath is not the tracked hooks/.
//
// Not held here, and held by review: what the real hatch does when pre-push and pre-push-tier call it;
// tools/hatch.mod and tools/hatch.sum on main, which pick the hatch task hooks builds and installs;
// and a Taskfile whose hooks task points core.hooksPath at another folder, which
// takes effect only when task hooks runs on that tree, and running task there runs that tree's code
// anyway. A file in hooks/ that the checkout has but git does not track, such as an editor's, is red
// here as well: git would run it just the same.
//
// It has no code of its own; its tests read the module's tree and run copies of its hooks.
package hookfiles
