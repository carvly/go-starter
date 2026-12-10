import { Plus } from "lucide-react";
import { useState } from "react";

import { createAccountRequestMeta } from "@/api/meta.gen";
import { useAppForm } from "@/components/form";
import { FormDrawer, useFormOpen } from "@/components/overlay";
import { Button } from "@/components/ui/button";

import { fieldError } from "@/lib/server-error";

import { USERNAME_ERRORS, useCreateAccount } from "./queries";
import { type TempPassword, TempPasswordDialog } from "./temp-password-dialog";

const { fields } = createAccountRequestMeta;

// 其余字段的约束来自 api/admin.yaml（src/api/meta.gen.ts）；用户名的格式与后端 staff 的
// usernamePattern 一致（domain 里再校验一次），spec 里只写了说明。
const schema = createAccountRequestMeta.form.extend({
  username: createAccountRequestMeta.form.shape.username
    .toLowerCase()
    .regex(/^[a-z0-9][a-z0-9._-]{1,63}$/, "2–64 个字符：小写字母、数字和 . _ -，以字母或数字开头"),
});

export function CreateAccountDrawer() {
  const drawer = useFormOpen();
  const [created, setCreated] = useState<TempPassword>();
  const create = useCreateAccount();
  const form = useAppForm({
    defaultValues: { username: "", display_name: "", super_admin: false },
    validators: { onSubmit: schema },
    onSubmit: async ({ value, formApi }) => {
      const body = schema.parse(value);
      let res;
      try {
        res = await create.mutateAsync({ ...body, display_name: body.display_name || undefined });
      } catch (e) {
        const message = fieldError(e, USERNAME_ERRORS);
        if (!message) throw e;
        formApi.setFieldMeta("username", (m) => ({ ...m, errorMap: { ...m.errorMap, onServer: message } }));
        return;
      }
      drawer.close();
      setCreated({
        username: res.account.username,
        password: res.temporary_password,
        expiresAt: res.temporary_password_expires_at,
        assignRoleTo: res.account.super_admin ? undefined : res.account.id,
      });
    },
  });

  return (
    <>
      <FormDrawer
        trigger={
          <Button>
            <Plus />
            新建员工
          </Button>
        }
        title="新建员工"
        submitText="创建并生成临时密码"
        form={form}
        open={drawer.open}
        onOpenChange={drawer.onOpenChange}
        onOpen={() => form.reset()}
      >
        <form.AppField name="username">{(f) => <f.TextField label={fields.username.title} autoComplete="off" autoFocus />}</form.AppField>
        <form.AppField name="display_name">
          {(f) => <f.TextField label={fields.display_name.title} description="不填时同用户名" />}
        </form.AppField>
        <form.AppField name="super_admin">
          {(f) => <f.SwitchField label={fields.super_admin.title} description="可以管理员工、角色，查看操作日志，并执行所有操作" />}
        </form.AppField>
      </FormDrawer>
      <TempPasswordDialog value={created} onClose={() => setCreated(undefined)} />
    </>
  );
}
