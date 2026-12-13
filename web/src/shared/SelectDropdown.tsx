import React, { useMemo } from 'react';
import { Select, type SelectOption as UiSelectOption } from '@tokeny/ui';

export interface SelectOption<T extends string = string> {
  value: T;
  label: string;
  description?: string;
  disabled?: boolean;
  dotColor?: string;
  badgeStyle?: {
    bg: string;
    color: string;
    border?: string;
  };
  avatar?: {
    text: string;
    color: string;
  };
}

export interface SelectDropdownProps<T extends string = string> {
  value: T;
  options: readonly SelectOption<T>[];
  onChange: (value: T) => void;
  placeholder?: string;
  disabled?: boolean;
  searchable?: boolean;
  searchPlaceholder?: string;
  size?: 'xs' | 'sm' | 'md';
  variant?: 'default' | 'ghost' | 'pill' | 'cell' | 'badge';
  leadingIcon?: React.ReactNode;
  align?: 'left' | 'right';
  minMenuWidth?: number;
  className?: string;
  buttonClassName?: string;
  stopPropagation?: boolean;
  'aria-label'?: string;
  'data-testid'?: string;
  title?: string;
}

export function SelectDropdown<T extends string = string>({
  value,
  options,
  onChange,
  placeholder = '请选择',
  disabled = false,
  searchable = false,
  size = 'sm',
  variant = 'default',
  className = '',
  buttonClassName = '',
  stopPropagation = false,
  'aria-label': ariaLabel,
  'data-testid': dataTestId,
  title,
}: SelectDropdownProps<T>): React.ReactElement {
  const uiOptions = useMemo<UiSelectOption[]>(
    () =>
      options.map((o) => ({
        value: o.value,
        label: o.label,
        description: o.description,
        disabled: o.disabled,
        icon: o.avatar ? (
          <span
            style={{ backgroundColor: o.avatar.color }}
            className="inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-full text-[9px] font-bold text-white"
          >
            {o.avatar.text}
          </span>
        ) : o.dotColor ? (
          <span
            style={{ backgroundColor: o.dotColor }}
            className="inline-block h-2 w-2 shrink-0 rounded-full"
          />
        ) : undefined,
      })),
    [options]
  );

  const uiSize = size === 'md' ? 'md' : 'sm';
  const compactCls =
    size === 'xs'
      ? '!h-6 !min-h-[24px] !px-2 !text-[11px] !rounded-md'
      : variant === 'ghost' || variant === 'cell'
      ? '!border-transparent !bg-transparent hover:!bg-subtle'
      : variant === 'pill'
      ? '!rounded-full'
      : '';

  return (
    <div
      className={className}
      data-testid={dataTestId}
      title={title}
      onClick={stopPropagation ? (e) => e.stopPropagation() : undefined}
      onMouseDown={stopPropagation ? (e) => e.stopPropagation() : undefined}
    >
      <Select
        value={value}
        options={uiOptions}
        onValueChange={(next) => {
          if (typeof next === 'string') onChange(next as T);
        }}
        placeholder={placeholder}
        disabled={disabled}
        searchable={searchable}
        size={uiSize}
        aria-label={ariaLabel}
        className={`${compactCls} ${buttonClassName}`.trim()}
      />
    </div>
  );
}
