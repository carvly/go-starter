import type { ComponentProps, ReactNode } from "react";
import { roleRequestMeta } from "@/api/meta.gen";
import { useAppForm } from "@/components/form";
import { FormDrawer, useFormOpen } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { toast } from "@/components/ui/toast";

import { fieldError } from "@/lib/server-error";

import { ROLE_NAME_ERRORS, type Role, useCreateRole, useUpdateRole } from "./queries";

const { fields, form: schema } = roleRequestMeta;

const defaults = (role?: Role) => ({ name: role?.name ?? "", description: role?.description ?? "" });

// RoleFormDrawer 新建（不传 role）或修改角色名和说明。
type RoleFormDrawerProps = { role?: Role; children: ReactNode } & Pick<ComponentProps<typeof Button>, "variant" | "size">;

export function RoleFormDrawer({ role, children, variant, size }: RoleFormDrawerProps) {
  const drawer = useFormOpen();
  const create = useCreateRole();
  const update = useUpdateRole();
  const form = useAppForm({
    defaultValues: defaults(role),
    validators: { onSubmit: schema },
    onSubmit: async ({ value, formApi }) => {
      const body = schema.parse(value);
      try {
        if (role) await update.mutateAsync({ id: role.id, ...body });
        else await create.mutateAsync(body);
      } catch (e) {
        const message = fieldError(e, ROLE_NAME_ERRORS);
        if (!message) throw e;
        formApi.setFieldMeta("name", (m) => ({ ...m, errorMap: { ...m.errorMap, onServer: message } }));
        return;
      }
      drawer.close();
      if (!role) {
        toast.add({ title: "角色已创建", description: "点这一行的“权限”勾选它能做的事，在员工详情里把它分配给员工，两步顺序不限。" });
      }
    },
  });

  return (
    <FormDrawer
      trigger={
        <Button variant={variant} size={size}>
          {children}
        </Button>
      }
      title={role ? "修改角色" : "新建角色"}
      submitText="保存"
      form={form}
      open={drawer.open}
      onOpenChange={drawer.onOpenChange}
      onOpen={() => form.reset(defaults(role))}
    >
      <form.AppField name="name">{(f) => <f.TextField label={fields.name.title} autoFocus />}</form.AppField>
      <form.AppField name="description">{(f) => <f.TextareaField label={fields.description.title} />}</form.AppField>
    </FormDrawer>
  );
}
