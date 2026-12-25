import { describe, it, expect, vi } from 'vitest'
import { act, cleanup, render, screen, fireEvent } from '@testing-library/react'
import { HostTools } from './HostTools'
import { codexHookTool } from './codexHookTool'
import type { HostToolItemProps } from './HostToolItem'
import type { CodexHook } from '../schemas'
import type { TaskActionResult } from '../hooks/useTasks'

type CodexToolProps = Omit<HostToolItemProps, 'tool'>

function props(hook: CodexHook, overrides: Partial<CodexToolProps> = {}): CodexToolProps {
  return {
    host: 'gpu-box',
    load: vi.fn().mockResolvedValue({ ok: true, launched: hook }),
    install: vi.fn().mockResolvedValue({ ok: true, launched: { status: 'installed' } }),
    setAuto: vi.fn().mockResolvedValue({ ok: true, launched: { auto_update: true } }),
    ...overrides,
  }
}

async function renderItem(p: CodexToolProps, alone = false) {
  await act(async () => {
    render(<HostTools host={p.host} label={p.label} alone={alone} tools={[codexHookTool(p)]} />)
  })
}

const checkbox = () => screen.getByRole('checkbox', { name: 'Update automatically' })

describe('HostTools Codex hook updating by itself (issue #402)', () => {
  it('turns it on and off, starting from what the host has', async () => {
    const setAuto = vi.fn()
      .mockResolvedValueOnce({ ok: true, launched: { auto_update: true } })
      .mockResolvedValueOnce({ ok: true, launched: { auto_update: false } })
    await renderItem(props({ status: 'installed', auto_update: false }, { setAuto }))
    expect(checkbox()).not.toBeChecked()

    await act(async () => fireEvent.click(checkbox()))
    expect(setAuto).toHaveBeenLastCalledWith('gpu-box', true)
    expect(checkbox()).toBeChecked()
    await act(async () => fireEvent.click(checkbox()))
    expect(setAuto).toHaveBeenLastCalledWith('gpu-box', false)
    expect(checkbox()).not.toBeChecked()
  })

  it('says why the setting was not saved, and keeps it as it was', async () => {
    let answer!: (value: TaskActionResult<{ auto_update: boolean }>) => void
    const setAuto = vi.fn(() => new Promise<TaskActionResult<{ auto_update: boolean }>>((r) => { answer = r }))
    await renderItem(props({ status: 'outdated', auto_update: false }, { setAuto }))

    fireEvent.click(checkbox())
    expect(checkbox()).toBeDisabled()
    await act(async () => answer({ ok: false, error: 'parsing codex hook settings file: unexpected end' }))
    expect(screen.getByRole('alert')).toHaveTextContent('Could not save: parsing codex hook settings file: unexpected end')
    expect(checkbox()).not.toBeChecked()
    expect(checkbox()).toBeEnabled()
  })

  it('says the hook was updated by itself, and to trust it', async () => {
    await renderItem(props({ status: 'installed', auto_update: true, auto_updated: true }))
    expect(checkbox()).toBeChecked()
    expect(screen.getByRole('status')).toHaveTextContent("Updated automatically. Trust it in codex's /hooks")
  })

  it('says why updating by itself failed, keeps Update, and clears the reason once it is pressed', async () => {
    await renderItem(props({ status: 'outdated', auto_update: true, auto_error: 'install the codex hook on gpu-box: Permission denied' }))
    expect(screen.getByRole('alert')).toHaveTextContent('Could not update automatically: install the codex hook on gpu-box: Permission denied')
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Update Codex input notifications on gpu-box' }))
    })
    expect(screen.queryByText(/Could not update automatically/)).toBeNull()
  })

  it('says the setting could not be read, rather than that an update failed, and cannot be changed', async () => {
    await renderItem(props({ status: 'outdated', auto_settings_error: 'parsing codex hook settings file: unexpected end' }))
    expect(screen.getByRole('alert')).toHaveTextContent('Could not read the setting: parsing codex hook settings file: unexpected end')
    expect(screen.queryByText(/Could not update automatically/)).toBeNull()
    expect(checkbox()).toBeDisabled()
  })

  it('does not read the hook again once it is turned on: the stream carries the refresh', async () => {
    const load = vi.fn()
      .mockResolvedValueOnce({ ok: true, launched: { status: 'outdated', auto_update: false } })
      .mockResolvedValueOnce({ ok: true, launched: { status: 'installed', auto_update: true, auto_updated: true } })
    await renderItem(props({ status: 'outdated' }, { load }))

    await act(async () => fireEvent.click(checkbox()))
    expect(load).toHaveBeenCalledTimes(1)
    expect(checkbox()).toBeChecked()
  })

  it.each([
    ['installed', false],
    ['outdated', true],
  ] as const)('does not check again when a %s hook that was on=%s is changed', async (status, wasOn) => {
    const p = props({ status, auto_update: wasOn }, {
      setAuto: vi.fn().mockResolvedValue({ ok: true, launched: { auto_update: !wasOn } }),
    })
    await renderItem(p)
    await act(async () => fireEvent.click(checkbox()))
    expect(p.load).toHaveBeenCalledTimes(1)
  })

  it('cannot be changed while Update runs, nor Update pressed while it is saved', async () => {
    let installed!: (value: TaskActionResult<CodexHook>) => void
    let saved!: (value: TaskActionResult<{ auto_update: boolean }>) => void
    const install = vi.fn(() => new Promise<TaskActionResult<CodexHook>>((r) => { installed = r }))
    const setAuto = vi.fn(() => new Promise<TaskActionResult<{ auto_update: boolean }>>((r) => { saved = r }))
    await renderItem(props({ status: 'outdated', auto_update: true }, { install, setAuto }))
    const button = screen.getByRole('button', { name: 'Update Codex input notifications on gpu-box' })

    fireEvent.click(button)
    expect(checkbox()).toBeDisabled()
    await act(async () => installed({ ok: false, error: 'exit status 1' }))
    expect(checkbox()).toBeEnabled()

    fireEvent.click(checkbox())
    expect(button).toBeDisabled()
    await act(async () => saved({ ok: true, launched: { auto_update: false } }))
    expect(button).toBeEnabled()
  })

  it('is offered only on a host whose hook can be installed', async () => {
    const offered: string[] = []
    for (const status of ['missing', 'outdated', 'installed', 'absent', 'unknown', 'invalid'] as const) {
      await act(async () => {
        render(<HostTools host="gpu-box" alone tools={[codexHookTool(props({ status }))]} />)
      })
      if (screen.queryByRole('checkbox')) offered.push(status)
      cleanup()
    }
    expect(offered).toEqual(['missing', 'outdated', 'installed'])
  })
})

describe('HostTools Codex hook (issue #396)', () => {
  it.each([
    ['missing', 'Install'],
    ['outdated', 'Update'],
  ] as const)('offers %s hosts the %s button, and says to trust the hook after it', async (status, label) => {
    const p = props({ status })
    await renderItem(p)

    expect(p.load).toHaveBeenCalledWith('gpu-box')
    const section = screen.getByRole('group', { name: 'Codex input notifications' })
    expect(section).toBeInTheDocument()
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: `${label} Codex input notifications on gpu-box` }))
    })

    expect(p.install).toHaveBeenCalledWith('gpu-box')
    expect(screen.queryByRole('button', { name: /Codex input notifications on/ })).toBeNull()
    expect(section).toHaveTextContent('Installed')
    expect(screen.getByRole('status')).toHaveTextContent("Trust it in codex's /hooks")
  })

  it('shows an installed hook with no button', async () => {
    await renderItem(props({ status: 'installed' }))
    expect(screen.getByRole('group', { name: 'Codex input notifications' })).toHaveTextContent('Installed')
    expect(screen.queryByRole('button')).toBeNull()
  })

  it('shows nothing for a host without codex, unless it is all the menu has', async () => {
    await renderItem(props({ status: 'absent' }))
    expect(screen.queryByRole('group', { name: 'Codex input notifications' })).toBeNull()
  })

  it('says there is no codex when it is all the menu has', async () => {
    await renderItem(props({ status: 'absent' }), true)
    expect(screen.getByRole('group', { name: 'Codex input notifications' })).toHaveTextContent('No Codex found on gpu-box')
  })

  it('shows a host it could not check as not checked, never as without codex', async () => {
    await renderItem(props({ status: 'unknown', error: 'run codex hook check on gpu-box: exit status 255' }))
    const section = screen.getByRole('group', { name: 'Codex input notifications' })
    expect(section).toHaveTextContent('Not checked: run codex hook check on gpu-box: exit status 255')
    expect(screen.queryByRole('button')).toBeNull()
  })

  it('shows a request that failed as not checked', async () => {
    await renderItem(props({ status: 'installed' }, { load: vi.fn().mockResolvedValue({ ok: false, error: 'HTTP 500' }) }))
    expect(screen.getByRole('group', { name: 'Codex input notifications' })).toHaveTextContent('Not checked: HTTP 500')
  })

  it('says why a hooks.json is left alone, with no button', async () => {
    await renderItem(props({ status: 'invalid', error: '~/.codex/hooks.json is not valid JSON' }))
    expect(screen.getByRole('alert')).toHaveTextContent('Cannot install: ~/.codex/hooks.json is not valid JSON')
    expect(screen.queryByRole('button')).toBeNull()
  })

  it('says why an install failed, and keeps the button for another try', async () => {
    let answer!: (value: TaskActionResult<CodexHook>) => void
    const install = vi.fn(() => new Promise<TaskActionResult<CodexHook>>((r) => { answer = r }))
    await renderItem(props({ status: 'missing' }, { install }))

    const button = screen.getByRole('button', { name: 'Install Codex input notifications on gpu-box' })
    fireEvent.click(button)
    expect(button).toBeDisabled()
    expect(button).toHaveTextContent('Installing…')
    await act(async () => answer({ ok: false, error: 'run codex hook install on gpu-box: exit status 1' }))

    expect(screen.getByRole('alert')).toHaveTextContent('Could not install: run codex hook install on gpu-box: exit status 1')
    expect(button).toBeEnabled()
    expect(screen.queryByRole('status')).toBeNull()
  })
})

describe('HostTools stream state', () => {
  it('shows the stream’s answer while making the menu’s one fresh check', async () => {
    const p = props({ status: 'missing' })
    const hostTools = new Map([[`gpu-box\0codex-hook`, {
      host: 'gpu-box', tool: 'codex-hook', revision: 2,
      state: { status: 'installed' as const, auto_update: true },
    }]])
    await act(async () => {
      render(<HostTools host="gpu-box" tools={[codexHookTool(p)]} hostTools={hostTools} />)
    })

    expect(p.load).toHaveBeenCalledTimes(1)
    expect(screen.getByRole('group', { name: 'Codex input notifications' })).toHaveTextContent('Installed')
    expect(checkbox()).toBeChecked()
  })


  it('lets the management answer replace the stream answer it superseded', async () => {
    const p = props({ status: 'outdated' }, {
      install: vi.fn().mockResolvedValue({ ok: true, launched: { status: 'installed' } }),
    })
    const hostTools = new Map([[`gpu-box codex-hook`, {
      host: 'gpu-box', tool: 'codex-hook', revision: 2,
      state: { status: 'outdated' as const, auto_update: false },
    }]])
    await act(async () => {
      render(<HostTools host="gpu-box" tools={[codexHookTool(p)]} hostTools={hostTools} />)
    })

    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Update Codex input notifications on gpu-box' }))
    })

    expect(screen.queryByRole('button', { name: 'Update Codex input notifications on gpu-box' })).toBeNull()
    expect(screen.getByRole('group', { name: 'Codex input notifications' })).toHaveTextContent('Installed')
  })

  it('follows a newer stream answer while the menu stays open', async () => {
    const p = props({ status: 'missing' })
    const before = new Map([[`gpu-box\0codex-hook`, {
      host: 'gpu-box', tool: 'codex-hook', revision: 2,
      state: { status: 'outdated' as const, auto_update: true },
    }]])
    const after = new Map([[`gpu-box\0codex-hook`, {
      host: 'gpu-box', tool: 'codex-hook', revision: 3,
      state: { status: 'installed' as const, auto_update: true, auto_updated: true },
    }]])
    let rerender!: (ui: React.ReactElement) => void
    await act(async () => {
      ;({ rerender } = render(<HostTools host="gpu-box" tools={[codexHookTool(p)]} hostTools={before} />))
    })
    expect(screen.getByRole('button', { name: 'Update Codex input notifications on gpu-box' })).toBeInTheDocument()

    await act(async () => {
      rerender(<HostTools host="gpu-box" tools={[codexHookTool(p)]} hostTools={after} />)
    })

    expect(p.load).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('button', { name: 'Update Codex input notifications on gpu-box' })).toBeNull()
    expect(screen.getByRole('status')).toHaveTextContent('Updated automatically.')
  })
})
