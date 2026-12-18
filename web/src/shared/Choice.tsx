import { Select } from '@base-ui/react/select'
import { Check, ChevronDown } from 'lucide-react'
import {
  Children,
  isValidElement,
  useCallback,
  useMemo,
  useState,
  type AriaAttributes,
  type ComponentProps,
  type ReactNode,
} from 'react'
import './controls.css'

type Value = string | number
type Props = AriaAttributes &
  Pick<
    ComponentProps<'button'>,
    'id' | 'disabled' | 'autoFocus' | 'onFocus' | 'className' | 'title' | 'name'
  > & {
    value?: Value
    defaultValue?: Value
    required?: boolean
    onValueChange?: (value: string) => void
    renderMark?: (value: string) => ReactNode
    children: ReactNode
  }
type Item = { value: string; label: string; disabled?: boolean }
type Group = { label?: string; items: Item[] }

// Reuse the existing option/optgroup declarations, including omitted values
// and numeric keys. The browser receives Base UI items, never a native menu.
function choices(children: ReactNode) {
  const groups: Group[] = []
  const items: Item[] = []
  let current: Group | undefined
  function visit(nodes: ReactNode) {
    Children.forEach(nodes, (child) => {
      if (!isValidElement<ComponentProps<'option'>>(child)) return
      const { children: content, value, disabled } = child.props
      if (child.type === 'optgroup') {
        current = { label: child.props.label, items: [] }
        groups.push(current)
        visit(content)
        current = undefined
      } else if (child.type === 'option') {
        if (!current) {
          current = { items: [] }
          groups.push(current)
        }
        const label = Children.toArray(content).join('')
        const item = { value: String(value ?? label), label, disabled }
        current.items.push(item)
        items.push(item)
      }
    })
  }
  visit(children)
  // Reset Base UI's cached list if a dependent field replaces the choices.
  // Otherwise it may dispatch the initial value over the caller's new value.
  return { groups, items, listKey: JSON.stringify(items.map(({ value }) => value)) }
}

function Items({ groups, renderMark }: { groups: Group[]; renderMark?: Props['renderMark'] }) {
  return groups.map(({ label, items }, index) => (
    <Select.Group key={index}>
      {label && <Select.GroupLabel className="rr-select-group">{label}</Select.GroupLabel>}
      {items.map((item) => (
        <Select.Item
          key={item.value}
          className="rr-select-item"
          data-value={item.value}
          value={item.value}
          disabled={item.disabled}
        >
          <Select.ItemText>
            {renderMark?.(item.value)}
            {item.label}
          </Select.ItemText>
          <Select.ItemIndicator>
            <Check size={15} strokeWidth={2.3} aria-hidden />
          </Select.ItemIndicator>
        </Select.Item>
      ))}
    </Select.Group>
  ))
}

export function Choice({
  children,
  value,
  defaultValue,
  required,
  onValueChange,
  disabled,
  name,
  id,
  className = '',
  renderMark,
  ...trigger
}: Props) {
  const { groups, items, listKey } = useMemo(() => choices(children), [children])
  const [local, setLocal] = useState(defaultValue)
  const selected =
    items.find((item) => item.value === String(value ?? local)) ??
    items.find((item) => !item.disabled) ??
    items[0]
  // Escape scroll clipping in inline settings while retaining the theme.
  // True modal dialogs require their own host for focus and top-layer ordering.
  const [host, setHost] = useState<HTMLElement | null>(null)
  const locate = useCallback((el: HTMLButtonElement | null) => {
    if (el) setHost(el.closest<HTMLElement>('dialog:not(.rr-page), .rr'))
  }, [])
  return (
    <Select.Root<string>
      modal={false}
      id={id}
      name={name}
      required={required}
      disabled={disabled || !items.length}
      value={selected?.value ?? null}
      onValueChange={(next) => {
        if (next === null) return
        if (value === undefined) setLocal(next)
        onValueChange?.(next)
      }}
    >
      <Select.Trigger
        ref={locate}
        className={'rr-select ' + className}
        value={selected?.value ?? ''}
        {...trigger}
      >
        <span>
          {selected && renderMark?.(selected.value)}
          {selected?.label || '暂无可选项'}
        </span>
        <ChevronDown size={15} aria-hidden />
      </Select.Trigger>
      <Select.Portal className="rr-select-portal" container={host ?? undefined}>
        <Select.Positioner
          key={listKey}
          className="rr-select-anchor"
          sideOffset={5}
          align="start"
          alignItemWithTrigger={false}
          collisionPadding={8}
        >
          <Select.Popup className="rr-select-popup">
            <Select.List className="rr-select-list">
              <Items groups={groups} renderMark={renderMark} />
            </Select.List>
          </Select.Popup>
        </Select.Positioner>
      </Select.Portal>
    </Select.Root>
  )
}
