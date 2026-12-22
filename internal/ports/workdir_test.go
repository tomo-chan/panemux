package ports

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWorkdirPathAbsolute(t *testing.T) {
	p := AbsoluteWorkdirPath("/repo/project")

	path, ok := p.Absolute()
	assert.True(t, ok)
	assert.Equal(t, "/repo/project", path)
	root, relative, ok := p.Home()
	assert.False(t, ok)
	assert.Equal(t, "/repo/project", root)
	assert.Empty(t, relative)
	assert.Equal(t, "/repo/project", p.String())
}

func TestWorkdirPathHome(t *testing.T) {
	p := HomeWorkdirPath("/.claude/projects/", "/session-dir/")

	path, ok := p.Absolute()
	assert.False(t, ok)
	assert.Equal(t, ".claude/projects", path)
	root, relative, ok := p.Home()
	assert.True(t, ok)
	assert.Equal(t, ".claude/projects", root)
	assert.Equal(t, "session-dir", relative)
	assert.Equal(t, ".claude/projects/session-dir", p.String())
}

func TestWorkdirPathJoinAbsolute(t *testing.T) {
	base := AbsoluteWorkdirPath("/repo/project")

	assert.Equal(t, "/repo/project", base.Join().String())
	assert.Equal(t, "/repo/project/file.jsonl", base.Join("file.jsonl").String())
	assert.Equal(t, "/repo/project/nested/file.jsonl", base.Join("nested", "file.jsonl").String())
}

func TestWorkdirPathJoinHome(t *testing.T) {
	base := HomeWorkdirPath(".claude/projects", "")

	assert.Equal(t, ".claude/projects", base.Join().String())
	assert.Equal(t, ".claude/projects/session.jsonl", base.Join("session.jsonl").String())

	withRelative := HomeWorkdirPath(".claude/projects", "encoded")
	assert.Equal(t, ".claude/projects/encoded/subagents/a.jsonl", withRelative.Join("subagents", "a.jsonl").String())
}

func TestWorkdirPathHomeStringWithoutRelative(t *testing.T) {
	assert.Equal(t, ".codex/sessions", HomeWorkdirPath(".codex/sessions", "").String())
}

func TestWorkdirPathJoinDotResult(t *testing.T) {
	base := HomeWorkdirPath(".claude/projects", "encoded")

	assert.Equal(t, base, base.Join("."))
}
