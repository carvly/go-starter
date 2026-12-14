import { useSuspenseQuery } from "@tanstack/react-query";
import { Link, Outlet } from "@tanstack/react-router";
import { ArrowLeft } from "lucide-react";

import {
  identityProviderMeta,
  userMeta,
  userSessionClientMeta,
  userSessionDeviceClassMeta,
  userSessionMeta,
  userStatusMeta,
} from "@/api/meta.gen";
import { DateTimeCell, EnumCell, TextCell } from "@/components/data-table/cells";
import { ConfirmButton } from "@/components/confirm-button";
import { RouteTabs } from "@/components/layout/route-tabs";
import { DescriptionItem, DescriptionList } from "@/components/overlay";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { toast } from "@/components/ui/toast";
import { useCan } from "@/lib/session";
import { formatDateTime } from "@/lib/format";

import { UserActions } from "./actions";
import { useKickUserSession, userIdentitiesQuery, userQuery, userSessionsQuery } from "./queries";

const { fields } = userMeta;

// UserDetailLayout 是用户详情的布局：用户头部、页签栏和当前页签。页签是 /users/$id 下带 staticData.tab 的子路由，
// 基本信息由 user 提供，其他模块各自挂自己的页签（见 docs/agents/admin.md 的"详情页的子页签"）。
export function UserDetailLayout({ id, routeId }: { id: string; routeId: string }) {
  const { data: v } = useSuspenseQuery(userQuery(id));
  return (
    <div className="flex flex-col gap-4">
      <Link to="/users" className="flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="size-4" />
        用户
      </Link>
      <Card>
        <CardHeader>
          <CardTitle>{v.display_name}</CardTitle>
          <CardDescription>
            <EnumCell value={v.status} labels={userStatusMeta.labels} /> · 创建于 {formatDateTime(v.created_at)} · 更新于{" "}
            {formatDateTime(v.updated_at)}
          </CardDescription>
        </CardHeader>
        <CardContent className="flex flex-wrap gap-2">
          <UserActions user={v} />
        </CardContent>
      </Card>
      <RouteTabs parent={routeId} params={{ id }} />
      <Outlet />
    </div>
  );
}

// UserProfileTab 是"基本信息"页签：资料、登录方式和登录会话。
export function UserProfileTab({ id }: { id: string }) {
  const { data: v } = useSuspenseQuery(userQuery(id));
  const { data: identities } = useSuspenseQuery(userIdentitiesQuery(id));
  const { data: sessions } = useSuspenseQuery(userSessionsQuery(id));
  const canKick = useCan("user:kick");
  const kick = useKickUserSession(id);
  return (
    <div className="flex flex-col gap-4">
      <Card>
        <CardHeader>
          <CardTitle>资料</CardTitle>
        </CardHeader>
        <CardContent>
          <DescriptionList>
            <DescriptionItem label={fields.display_name.title}>
              <TextCell value={v.display_name} />
            </DescriptionItem>
            <DescriptionItem label={fields.avatar_url.title}>
              <TextCell value={v.avatar_url} />
            </DescriptionItem>
            <DescriptionItem label={fields.status.title}>
              <EnumCell value={v.status} labels={userStatusMeta.labels} />
            </DescriptionItem>
            <DescriptionItem label={fields.signup_client.title}>
              <EnumCell value={v.signup_client} labels={userSessionClientMeta.labels} />
            </DescriptionItem>
            <DescriptionItem label={fields.signup_source.title}>
              <TextCell value={v.signup_source} />
            </DescriptionItem>
            <DescriptionItem label={fields.created_at.title}>
              <DateTimeCell value={v.created_at} />
            </DescriptionItem>
            <DescriptionItem label={fields.updated_at.title}>
              <DateTimeCell value={v.updated_at} />
            </DescriptionItem>
          </DescriptionList>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>登录方式</CardTitle>
          <CardDescription>由登录创建，不能在后台增删。</CardDescription>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>登录方式</TableHead>
                <TableHead>账号标识</TableHead>
                <TableHead>最近登录</TableHead>
                <TableHead>绑定时间</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {identities.items.map((item) => (
                <TableRow key={item.id}>
                  <TableCell>
                    <EnumCell value={item.provider} labels={identityProviderMeta.labels} />
                  </TableCell>
                  <TableCell className="font-mono text-xs">{item.subject}</TableCell>
                  <TableCell>{item.last_login_at ? formatDateTime(item.last_login_at) : "—"}</TableCell>
                  <TableCell>{formatDateTime(item.created_at)}</TableCell>
                </TableRow>
              ))}
              {identities.items.length === 0 && (
                <TableRow>
                  <TableCell colSpan={4} className="text-muted-foreground">
                    没有登录方式
                  </TableCell>
                </TableRow>
              )}
            </TableBody>
          </Table>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>登录会话</CardTitle>
          <CardDescription>踢下线后，对方在该设备上立即需要重新登录。</CardDescription>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{userSessionMeta.fields.client.title}</TableHead>
                <TableHead>{userSessionMeta.fields.client_version.title}</TableHead>
                <TableHead>{userSessionMeta.fields.device_class.title}</TableHead>
                <TableHead>设备名</TableHead>
                <TableHead>登录 IP</TableHead>
                <TableHead>登录时间</TableHead>
                <TableHead>最近使用</TableHead>
                <TableHead />
              </TableRow>
            </TableHeader>
            <TableBody>
              {sessions.items.map((s) => (
                <TableRow key={s.id}>
                  <TableCell>
                    <EnumCell value={s.client} labels={userSessionClientMeta.labels} />
                    {s.client_os && <span className="text-muted-foreground"> · {s.client_os}</span>}
                  </TableCell>
                  <TableCell className="font-mono text-xs">{s.client_version || "—"}</TableCell>
                  <TableCell>
                    {s.device_class ? <EnumCell value={s.device_class} labels={userSessionDeviceClassMeta.labels} /> : "—"}
                  </TableCell>
                  <TableCell>{s.device_name || "—"}</TableCell>
                  <TableCell className="font-mono text-xs">{s.ip}</TableCell>
                  <TableCell>{formatDateTime(s.created_at)}</TableCell>
                  <TableCell>{formatDateTime(s.last_used_at)}</TableCell>
                  <TableCell className="text-right">
                    {canKick && (
                      <ConfirmButton
                        title="踢下线？"
                        description="该设备的登录立即失效，需要重新登录。"
                        confirmText="踢下线"
                        size="sm"
                        variant="outline"
                        disabled={kick.isPending}
                        onConfirm={() => kick.mutate(s.id, { onSuccess: () => toast.add({ title: "已踢下线" }) })}
                      >
                        踢下线
                      </ConfirmButton>
                    )}
                  </TableCell>
                </TableRow>
              ))}
              {sessions.items.length === 0 && (
                <TableRow>
                  <TableCell colSpan={8} className="text-muted-foreground">
                    没有活跃会话
                  </TableCell>
                </TableRow>
              )}
            </TableBody>
          </Table>
        </CardContent>
      </Card>
    </div>
  );
}
