import type { ReactNode } from "react";

import { billingChangeKindMeta } from "@/api/meta.gen";
import { DateTimeCell, EnumCell } from "@/components/data-table/cells";
import { TitleWithTip } from "@/components/info-tip";
import { DescriptionItem, DescriptionList } from "@/components/overlay";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { formatPeriod } from "@/lib/period";

import type { MembershipChange, Segment, Term } from "../queries";
import { useDefinitions } from "./definitions";
import { CauseLink, SourceLink } from "./display";

// 会员时长、时段和变动记录的显示：订单、订阅、退款详情和用户的「会员」页签共用。

type Position = MembershipChange["before"];

const units: [number, string][] = [
  [86400, "天"],
  [3600, "小时"],
  [60, "分钟"],
];

// formatSeconds 把剩余秒数换成"3 天 4 小时"：最多两个单位，不足 1 分钟按 1 分钟。
export function formatSeconds(seconds: number): string {
  if (seconds <= 0) return "0 分钟";
  const out: string[] = [];
  let rest = Math.max(seconds, 60);
  for (const [size, label] of units) {
    const n = Math.floor(rest / size);
    if (n > 0 && out.length < 2) out.push(`${n} ${label}`);
    if (n > 0) rest -= n * size;
    if (out.length === 2) break;
  }
  return out.join(" ");
}

// termLength 是一份时长原本有多长，如"1 个月 × 3"。
export function termLength(t: Pick<Term, "duration" | "count">): string {
  const one = formatPeriod(t.duration);
  return t.count > 1 ? `${one} × ${t.count}` : one;
}

// PositionText 是一份时长在时间线上的位置：时段写起止时间，被截断、等着重新放置的写剩余时长。
function PositionText({ p }: { p: Position }) {
  if (p.starts_at || p.ends_at) {
    return (
      <span className="whitespace-nowrap">
        <DateTimeCell value={p.starts_at} /> 至 <DateTimeCell value={p.ends_at} />
      </span>
    );
  }
  if (p.remaining_seconds !== undefined) return <span>排队中，剩余 {formatSeconds(p.remaining_seconds)}</span>;
  return <span className="text-muted-foreground">—</span>;
}

export const membershipTips = {
  segments: "会员在时间线上的每一段：哪个级别、从什么时候到什么时候。同一时刻只有一个级别生效，订阅的时段由 Apple 的状态决定。",
  changes: (
    <>
      <p>会员时长每次被放进时间线、让位或收回时记一条：起因、哪份时长、变动前后的位置。</p>
      <p>
        让位：用户得到更高级别的会员卡或订阅时，正在用的会员卡从那一刻截断，剩余部分排到后面接着用，不会丢。收回：退款、收回授予、作废兑换码时，
        正在用的截到当时，还在排队的直接去掉，后面的往前接上。已经用过的部分不追回。
      </p>
    </>
  ),
  term: "这笔购买或授予给了用户多久的会员。正在用的以时段的结束时间为准；被更高级别或订阅打断时，剩余部分排到后面接着用。",
} satisfies Record<string, ReactNode>;

// LoadingRow 是表格还在加载时的一行骨架，和 DataTable 的加载状态一致。
function LoadingRow({ colSpan }: { colSpan: number }) {
  return (
    <TableRow>
      <TableCell colSpan={colSpan}>
        <Skeleton className="h-6 w-full" />
      </TableCell>
    </TableRow>
  );
}

// SegmentsTable 列出会员时段。showSource 用于用户页这种来源混在一起的地方。
export function SegmentsTable({
  segments,
  showSource = false,
  empty,
  loading = false,
}: {
  segments: Segment[];
  showSource?: boolean;
  empty: string;
  loading?: boolean;
}) {
  const defs = useDefinitions();
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>级别</TableHead>
          <TableHead>开始</TableHead>
          <TableHead>结束</TableHead>
          {showSource && <TableHead>来源</TableHead>}
        </TableRow>
      </TableHeader>
      <TableBody>
        {segments.map((s) => (
          <TableRow key={s.id}>
            <TableCell>{defs.levelTitle(s.level)}</TableCell>
            <TableCell>
              <DateTimeCell value={s.starts_at} />
            </TableCell>
            <TableCell>
              <DateTimeCell value={s.ends_at} />
            </TableCell>
            {showSource && (
              <TableCell>
                <SourceLink type={s.source_type} id={s.source_id} />
              </TableCell>
            )}
          </TableRow>
        ))}
        {loading && <LoadingRow colSpan={showSource ? 4 : 3} />}
        {!loading && segments.length === 0 && (
          <TableRow>
            <TableCell colSpan={showSource ? 4 : 3} className="text-muted-foreground">
              {empty}
            </TableCell>
          </TableRow>
        )}
      </TableBody>
    </Table>
  );
}

// SegmentsCard 是一组会员时段的卡片（订阅详情的订阅时段、用户的全部时段）。
export function SegmentsCard({
  segments,
  title = "会员时段",
  showSource,
  empty = "没有会员时段",
  loading,
  footer,
}: {
  segments: Segment[];
  title?: string;
  showSource?: boolean;
  empty?: string;
  loading?: boolean;
  footer?: ReactNode;
}) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <TitleWithTip tip={membershipTips.segments}>{title}</TitleWithTip>
        </CardTitle>
      </CardHeader>
      <CardContent>
        <SegmentsTable segments={segments} showSource={showSource} empty={empty} loading={loading} />
        {footer}
      </CardContent>
    </Card>
  );
}

// TermRemaining 是一份时长现在还剩多少：没返回剩余时长的还没开始过，不显示（剩余就是原本的时长）。
function TermRemaining({ term }: { term: Term }) {
  if (term.revoked_at)
    return (
      <DescriptionItem label="已收回">
        <DateTimeCell value={term.revoked_at} />
      </DescriptionItem>
    );
  if (term.remaining_seconds === undefined) return null;
  return <DescriptionItem label="剩余">{term.remaining_seconds > 0 ? formatSeconds(term.remaining_seconds) : "已用完"}</DescriptionItem>;
}

// TermCard 是一笔购买给的会员时长：级别、多长、现在的状态，以及它在时间线上的时段。
export function TermCard({ term, segments }: { term: Term; segments: Segment[] }) {
  const defs = useDefinitions();
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <TitleWithTip tip={membershipTips.term}>会员时长</TitleWithTip>
        </CardTitle>
        <CardDescription>用户因为这笔购买得到的会员，以及它排在时间线上的哪几段。</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <DescriptionList>
          <DescriptionItem label="级别">{defs.levelTitle(term.level)}</DescriptionItem>
          <DescriptionItem label="时长">{termLength(term)}</DescriptionItem>
          <TermRemaining term={term} />
        </DescriptionList>
        <SegmentsTable segments={segments} empty={term.revoked_at ? "已收回，没有用过" : "还在排队，没有开始"} />
      </CardContent>
    </Card>
  );
}

// ChangesCard 列出会员时长的变动记录。showCause 为 false 时（退款详情：起因就是这笔退款）不显示起因列。
export function ChangesCard({
  changes,
  title = "变动记录",
  empty = "没有变动记录",
  showCause = true,
  loading = false,
  footer,
}: {
  changes: MembershipChange[];
  title?: string;
  empty?: string;
  showCause?: boolean;
  loading?: boolean;
  footer?: ReactNode;
}) {
  const defs = useDefinitions();
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <TitleWithTip tip={membershipTips.changes}>{title}</TitleWithTip>
        </CardTitle>
      </CardHeader>
      <CardContent>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>时间</TableHead>
              {showCause && <TableHead>起因</TableHead>}
              <TableHead>变动</TableHead>
              <TableHead>时长</TableHead>
              <TableHead>变动前</TableHead>
              <TableHead>变动后</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {changes.map((c) => (
              <TableRow key={c.id}>
                <TableCell>
                  <DateTimeCell value={c.created_at} />
                </TableCell>
                {showCause && (
                  <TableCell>
                    <CauseLink type={c.cause} id={c.cause_id} />
                  </TableCell>
                )}
                <TableCell className="whitespace-nowrap">
                  <EnumCell value={c.kind} labels={billingChangeKindMeta.labels} />
                </TableCell>
                <TableCell className="whitespace-nowrap">
                  {defs.levelTitle(c.level)}（<SourceLink type={c.source_type} id={c.source_id} />）
                </TableCell>
                <TableCell>
                  <PositionText p={c.before} />
                </TableCell>
                <TableCell>
                  <PositionText p={c.after} />
                </TableCell>
              </TableRow>
            ))}
            {loading && <LoadingRow colSpan={showCause ? 6 : 5} />}
            {!loading && changes.length === 0 && (
              <TableRow>
                <TableCell colSpan={showCause ? 6 : 5} className="text-muted-foreground">
                  {empty}
                </TableCell>
              </TableRow>
            )}
          </TableBody>
        </Table>
        {footer}
      </CardContent>
    </Card>
  );
}
