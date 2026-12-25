import React from 'react'
import type { TaskEventHostTool } from '../schemas'
import { hostToolKey } from '../utils/taskEvents'
import { HostToolItem } from './HostToolItem'
import type { HostToolItemProps, ToolDefinition } from './HostToolItem'

export type HostMenuTool = ToolDefinition & Pick<HostToolItemProps, 'load' | 'install' | 'setAuto'>
export interface HostToolsProps {
  host: string
  label?: string
  alone?: boolean
  tools: HostMenuTool[]
  /** The stream's latest host-tool answers, keyed by hostToolKey. */
  hostTools?: ReadonlyMap<string, TaskEventHostTool>
}

export const HostTools: React.FC<HostToolsProps> = ({ tools, hostTools, ...props }) => (
  <>
    {tools.map(tool => (
      <HostToolItem
        key={tool.id}
        {...props}
        tool={tool}
        load={tool.load}
        install={tool.install}
        setAuto={tool.setAuto}
        observed={hostTools?.get(hostToolKey(props.host, tool.id))?.state}
      />
    ))}
  </>
)
