import { ArrowDown, ArrowUp, Plus, Trash2 } from "lucide-react";
import type { ReactNode } from "react";

import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldError } from "@/components/ui/field";

import { FieldTitle, useFieldContext } from "./fields";

type ArrayFieldProps = {
  label: string;
  description?: ReactNode;
  tip?: ReactNode;
  itemLabel: string;
  createItem: () => unknown;
  min?: number;
  max?: number;
  disabled?: boolean;
  children: (index: number) => ReactNode;
};

export function ArrayField({ label, description, tip, itemLabel, createItem, min = 0, max, disabled, children }: ArrayFieldProps) {
  const field = useFieldContext<unknown[]>();
  const values = field.state.value;
  const invalid = field.state.meta.isTouched && field.state.meta.errors.length > 0;
  return (
    <Field data-invalid={invalid || undefined}>
      <div className="flex items-center justify-between gap-2">
        <FieldTitle label={label} tip={tip} />
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={disabled || (max !== undefined && values.length >= max)}
          onClick={() => field.pushValue(createItem())}
        >
          <Plus />
          添加{itemLabel}
        </Button>
      </div>
      {description && <FieldDescription>{description}</FieldDescription>}
      {min > 0 && (
        <FieldDescription>
          至少 {min} 行{max !== undefined ? `，最多 ${max} 行` : ""}
        </FieldDescription>
      )}
      {invalid && <FieldError errors={field.state.meta.errors} />}
      <div className="space-y-3">
        {values.map((_, index) => (
          <div key={index} className="rounded-lg border p-4">
            <div className="mb-3 flex items-center justify-between gap-2">
              <span className="text-sm font-medium">
                {itemLabel} {index + 1}
              </span>
              <div className="flex items-center gap-1">
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  aria-label={`上移${itemLabel} ${index + 1}`}
                  disabled={disabled || index === 0}
                  onClick={() => field.moveValue(index, index - 1)}
                >
                  <ArrowUp />
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  aria-label={`下移${itemLabel} ${index + 1}`}
                  disabled={disabled || index === values.length - 1}
                  onClick={() => field.moveValue(index, index + 1)}
                >
                  <ArrowDown />
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  aria-label={`删除${itemLabel} ${index + 1}`}
                  disabled={disabled || values.length <= min}
                  onClick={() => field.removeValue(index)}
                >
                  <Trash2 />
                </Button>
              </div>
            </div>
            <div className="space-y-4">{children(index)}</div>
          </div>
        ))}
      </div>
    </Field>
  );
}
