import { useQuery } from "@tanstack/react-query";
import { useRef, useState, type ReactElement } from "react";

import { billingRedeemBatchCreateRequestMeta, billingRedeemPurposeMeta, billingRedeemVoidRequestMeta } from "@/api/meta.gen";
import { useAppForm } from "@/components/form";
import { FormDialog, FormDrawer, useFormOpen } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";
import { newIdempotencyKey } from "@/lib/idempotency";
import { moneyInput } from "@/lib/field-schemas";

import { downloadRedeemCSV } from "./csv";
import {
  billingChannelsQuery,
  type RedeemBatchCreateResponse,
  useCreateRedeemBatch,
  useVoidRedeemBatch,
  useVoidRedeemCode,
} from "../queries";
import { type DefinitionsView, missing, only, useDefinitions, withCurrent } from "../shared/definitions";

// redeemTips 是新建批次表单各字段的 ⓘ 说明。
const redeemTips = {
  name: "只在后台显示，方便你认出这批码，例如“11 月电商渠道专业版会员”。",
  purpose: "只用于统计和报表，不影响兑换。",
  level: (
    <>
      <p>用户兑换后得到哪一级会员。</p>
      <p>已经是更高级别会员、或正在订阅的用户兑换不了，码仍然可用；同级的接在原来的到期时间之后。</p>
    </>
  ),
  duration: "每个码兑换多长时间的会员，例如 1 个月，最长 10 年。",
  codeCount: "这一批生成多少个码，最多 10000 个。",
  period: "不填开始时间表示立即可用，不填过期时间表示一直可用。",
  settle: "卖给渠道或企业时每个码的结算价，只用于对账报表，不算收入。免费赠送不用填。",
  oncePerUser: "打开后同一个用户在这批码里只能兑换一个。",
};

function createDefaults(defs: DefinitionsView) {
  return {
    name: "",
    purpose: "campaign",
    level: only(defs.levelOptions),
    duration: "P1M",
    code_count: "10",
    once_per_user: true,
    starts_at: "",
    expires_at: "",
    settle_price_cents: "",
  };
}

// CreateRedeemBatchDrawer 新建一批兑换码。
export function CreateRedeemBatchDrawer() {
  const drawer = useFormOpen();
  const { data: channels } = useQuery(billingChannelsQuery());
  const currency = channels?.currency;
  const defs = useDefinitions();
  const create = useCreateRedeemBatch();
  const key = useRef("");
  const [result, setResult] = useState<RedeemBatchCreateResponse>();
  const [downloaded, setDownloaded] = useState(false);
  const fields = billingRedeemBatchCreateRequestMeta.fields;
  const schema = billingRedeemBatchCreateRequestMeta.form.extend({
    settle_price_cents: moneyInput({ ...fields.settle_price_cents, currency }),
  });
  const form = useAppForm({
    defaultValues: createDefaults(defs),
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      const created = await create.mutateAsync({ key: key.current, body: schema.parse(value) });
      setResult(created);
      setDownloaded(false);
      drawer.close();
    },
  });
  const closeResult = () => {
    if (result?.codes?.length && !downloaded && !window.confirm("兑换码 CSV 还没下载。关闭后将无法再次取得这批明文，确定关闭吗？")) {
      return;
    }
    setResult(undefined);
  };
  return (
    <>
      <FormDrawer
        trigger={<Button>新建批次</Button>}
        title="新建兑换码批次"
        description="兑换码只在创建成功时显示一次，请当场下载保存。提交出错时可以放心重试，不会重复创建。"
        submitText="生成兑换码"
        form={form}
        open={drawer.open}
        onOpenChange={drawer.onOpenChange}
        loading={!channels || !defs.loaded}
        onOpen={() => {
          key.current = newIdempotencyKey();
          form.reset(createDefaults(defs));
        }}
      >
        <form.AppField name="name">{(f) => <f.TextField label={fields.name.title} tip={redeemTips.name} />}</form.AppField>
        <form.AppField name="purpose">
          {(f) => <f.SelectField label={fields.purpose.title} tip={redeemTips.purpose} options={enumOptions(billingRedeemPurposeMeta)} />}
        </form.AppField>
        <form.Subscribe selector={(state) => state.values.level}>
          {(level) => (
            <div className="grid gap-4 @md:grid-cols-2">
              <form.AppField name="level">
                {(f) => (
                  <f.SelectField
                    label={fields.level.title}
                    tip={redeemTips.level}
                    options={withCurrent(defs.levelOptions, level)}
                    description={defs.levelOptions.length === 0 ? missing("会员级别") : undefined}
                  />
                )}
              </form.AppField>
              <form.AppField name="duration">
                {(f) => <f.PeriodField label={fields.duration.title} tip={redeemTips.duration} placeholder="1" />}
              </form.AppField>
            </div>
          )}
        </form.Subscribe>
        <form.AppField name="code_count">
          {(f) => <f.NumberField label={fields.code_count.title} tip={redeemTips.codeCount} />}
        </form.AppField>
        <div className="grid gap-4 @md:grid-cols-2">
          <form.AppField name="starts_at">
            {(f) => <f.DateTimeField label={fields.starts_at.title} tip={redeemTips.period} placeholder="立即可用" />}
          </form.AppField>
          <form.AppField name="expires_at">
            {(f) => <f.DateTimeField label={fields.expires_at.title} tip={redeemTips.period} placeholder="一直可用" />}
          </form.AppField>
        </div>
        <form.AppField name="settle_price_cents">
          {(f) => <f.MoneyField label={fields.settle_price_cents.title} currency={currency} tip={redeemTips.settle} placeholder="不填" />}
        </form.AppField>
        <form.AppField name="once_per_user">
          {(f) => <f.SwitchField label={fields.once_per_user.title} tip={redeemTips.oncePerUser} />}
        </form.AppField>
      </FormDrawer>
      <Dialog
        open={result !== undefined}
        onOpenChange={(open) => {
          if (!open) closeResult();
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{result?.codes_unavailable ? "批次已经创建过" : "兑换码已生成"}</DialogTitle>
            <DialogDescription>
              {result?.codes_unavailable
                ? "这批码的明文已经发过一次。没拿到 CSV 的话，作废这批后重新生成。"
                : "请立即下载 CSV。刷新页面或关闭后，服务端不会再次返回明文。"}
            </DialogDescription>
          </DialogHeader>
          {result?.codes && (
            <Button
              disabled={downloaded}
              onClick={() => {
                downloadRedeemCSV(result.batch.name, result.codes ?? []);
                setDownloaded(true);
              }}
            >
              {downloaded ? "CSV 已下载" : "下载 CSV"}
            </Button>
          )}
          <Button variant="outline" onClick={closeResult}>
            关闭
          </Button>
        </DialogContent>
      </Dialog>
    </>
  );
}

export function VoidRedeemDialog({
  batchID,
  hash,
  trigger,
  onVoided,
}: {
  batchID?: string;
  hash?: string;
  trigger?: ReactElement;
  onVoided?: () => void;
}) {
  const dialog = useFormOpen();
  const voidBatch = useVoidRedeemBatch();
  const voidCode = useVoidRedeemCode();
  const schema = billingRedeemVoidRequestMeta.form;
  const defaults = { revoke: false, reason: "" };
  const form = useAppForm({
    defaultValues: defaults,
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      const body = schema.parse(value);
      if (batchID) await voidBatch.mutateAsync({ id: batchID, body });
      else if (hash) await voidCode.mutateAsync({ hash, body });
      dialog.close();
      onVoided?.();
      toast.add({ title: body.revoke && batchID ? "批次已作废，正在逐个收回已兑换的会员时长" : "已作废" });
    },
  });
  return (
    <FormDialog
      trigger={trigger ?? <Button variant="outline">作废</Button>}
      title={batchID ? "作废兑换码批次" : "作废兑换码"}
      description={
        batchID
          ? "未使用的码立即失效。选择收回时，已兑换的授予由后台任务逐个收回，可在详情查看进度。"
          : "操作按码哈希执行。选择收回时，已兑换的授予会同步收回。"
      }
      submitText="确认作废"
      form={form}
      open={dialog.open}
      onOpenChange={dialog.onOpenChange}
      onOpen={() => form.reset(defaults)}
    >
      <form.AppField name="reason">{(f) => <f.TextareaField label="作废原因" />}</form.AppField>
      <form.AppField name="revoke">
        {(f) => (
          <f.SwitchField
            label="同时收回已兑换的授予"
            description="兑换得到的会员时长收回：正在用的立即结束，还在排队的去掉；已经用过的不追回。"
          />
        )}
      </form.AppField>
    </FormDialog>
  );
}
