import { useQuery } from "@tanstack/react-query";

import { setRolePermissionsRequestMeta } from "@/api/meta.gen";
import { useAppForm } from "@/components/form";
import { FormDrawer, useFormOpen } from "@/components/overlay";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { toast } from "@/components/ui/toast";
import { selection, toggleSelection } from "@/lib/selection";

import { groupPermissions } from "./permission-groups";
import { type Role, permissionCatalogQuery, useSetRolePermissions } from "./queries";

const schema = setRolePermissionsRequestMeta.form;

// PermissionsDrawer 按模块勾选角色能做的事。
export function PermissionsDrawer({ role }: { role: Role }) {
  const drawer = useFormOpen();
  const { data: catalog } = useQuery({ ...permissionCatalogQuery, enabled: drawer.open });
  const save = useSetRolePermissions();
  const { groups, stale } = groupPermissions(catalog, role.permissions);
  const form = useAppForm({
    defaultValues: { permissions: selection(role.permissions) },
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      const { permissions } = schema.parse(value);
      await save.mutateAsync({ id: role.id, permissions: permissions.filter((c) => !stale.includes(c)) });
      drawer.close();
      toast.add({ title: "已保存" });
    },
  });

  return (
    <FormDrawer
      trigger={
        <Button variant="outline" size="sm">
          权限
        </Button>
      }
      title={`${role.name} 的权限`}
      description="勾选这个角色能做的事，按模块分组。保存后，对已分配这个角色的员工立即生效。"
      submitText="保存"
      form={form}
      open={drawer.open}
      onOpenChange={drawer.onOpenChange}
      loading={!catalog}
      onOpen={() => form.reset({ permissions: selection(role.permissions) })}
    >
      {catalog?.length === 0 && (
        <p className="text-sm text-muted-foreground">目前还没有可以勾选的权限：业务功能的后台页面上线后会出现在这里。</p>
      )}
      <form.AppField name="permissions" mode="array">
        {(f) => {
          const selected = f.state.value;
          const toggle = (codes: string[], on: boolean) => f.handleChange(toggleSelection(selected, codes, on));
          return groups.map((group) => {
            const codes = group.permissions.map((p) => p.code);
            const all = codes.every((c) => selected.includes(c));
            return (
              <fieldset key={group.tag} className="flex flex-col gap-2">
                <Label className="flex items-center gap-2">
                  <Checkbox checked={all} onCheckedChange={(checked) => toggle(codes, !!checked)} />
                  {group.title}
                </Label>
                <div className="ml-6 flex flex-col gap-2">
                  {group.permissions.map((p) => (
                    <Label key={p.code} className="flex items-start gap-2 font-normal">
                      <Checkbox
                        className="mt-0.5"
                        checked={selected.includes(p.code)}
                        onCheckedChange={(checked) => toggle([p.code], !!checked)}
                      />
                      <span className="flex flex-col gap-0.5">
                        <span>{p.operations.join("、") || p.code}</span>
                        <span className="font-mono text-xs text-muted-foreground">{p.code}</span>
                      </span>
                    </Label>
                  ))}
                </div>
              </fieldset>
            );
          });
        }}
      </form.AppField>
      {stale.length > 0 && (
        <p className="flex flex-wrap items-center gap-1 text-sm text-muted-foreground">
          已失效（接口已删除，保存时去掉）：
          {stale.map((code) => (
            <Badge key={code} variant="outline" className="font-mono">
              {code}
            </Badge>
          ))}
        </p>
      )}
    </FormDrawer>
  );
}
