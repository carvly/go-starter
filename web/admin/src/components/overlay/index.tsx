import { Dialog as DialogPrimitive } from "@base-ui/react/dialog";
import { XIcon } from "lucide-react";
import { type ComponentType, type ReactElement, type ReactNode, useEffect, useRef, useState } from "react";

import { ApiError } from "@/api/errors";

import { FormError, SubmitButton, onFormSubmit } from "@/components/form";
import { useFormContext } from "@/components/form/fields";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogOverlay,
  DialogPortal,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { isConflict } from "@/lib/server-error";

const conflictMessage = "这条数据在你打开表单之后被别人修改过，表单已换成最新内容。请确认后重新修改并保存。";

type FormApi = {
  handleSubmit: () => Promise<unknown>;
  state: { isSubmitting: boolean; isDefaultValue: boolean };
  AppForm: ComponentType<{ children?: ReactNode }>;
};

// 表单容器有两种，按操作的性质选，不按字段多少选：
// - FormDialog：对已有对象做一个带输入的动作（发起退款、作废、发放），提交的结果是"做了一件事"；
// - FormDrawer：新建或编辑一个资源（商品、优惠、角色），提交后保存的是一份以后还会查看、修改的配置。
//   从右侧滑出、撑满视口高度，背后的页面仍能看到。
// 两者的行为相同：
// - onOpen 在每次打开时调用，把表单重置成当前数据或空白，上次没提交的内容留着容易误提交；
//   重置用的值必须和 useAppForm 的 defaultValues 一致（打开时的预填也写进 defaultValues），
//   否则"有没有修改"的判断不准；
// - 有修改（当前值和默认值不同）时，点遮罩、按 Esc、点关闭或取消，先确认是否放弃；提交成功后由
//   调用方的 onSubmit 调 close() 关闭，不再确认；
// - onConflict 只用于编辑：保存时发现数据已被别人修改，取回最新数据并重置表单（带上新的 version），
//   容器保持打开，在固定的头部说明发生了什么；
// - 提交后有字段出错时，把第一个出错的字段滚进视口并聚焦，长表单里它可能在视口外；
// - 提交进行中不接受关闭：请求可能已经生效，关掉表单不等于没保存；
// - loading 表示表单依赖的数据（预填的来源、选项）还没取到：这时不显示字段、不能保存。数据到了以后
//   默认值随之更新，管理员还没填过，表单内容跟着换；先让人填再补默认值，"有没有修改"就不准了。
type FormContainerProps = {
  trigger: ReactElement;
  title: ReactNode;
  description?: ReactNode;
  submitText: string;
  form: FormApi;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onOpen?: () => void;
  onConflict?: () => Promise<void>;
  loading?: boolean;
  children: ReactNode;
};

export function FormDialog(props: FormContainerProps) {
  return <FormContainer {...props} kind="dialog" />;
}

export function FormDrawer(props: FormContainerProps) {
  return <FormContainer {...props} kind="drawer" />;
}

function FormContainer({
  kind,
  trigger,
  title,
  description,
  submitText,
  form,
  open,
  onOpenChange,
  onOpen,
  onConflict,
  loading = false,
  children,
}: FormContainerProps & { kind: "dialog" | "drawer" }) {
  const [notice, setNotice] = useState<string>();
  const [confirming, setConfirming] = useState(false);
  const [settled, setSettled] = useState(0);
  const body = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (settled > 0) revealInvalid(body.current);
  }, [settled]);

  const handleConflict = async (error: ApiError) => {
    if (!onConflict || !isConflict(error)) return;
    try {
      await onConflict();
      setNotice(conflictMessage);
    } catch {
      setNotice("这条数据在你打开表单之后被别人修改过，取最新内容失败。请关闭后重新打开。");
    }
  };
  const changeOpen = (next: boolean) => {
    if (next) {
      setNotice(undefined);
      setConfirming(false);
      onOpen?.();
      onOpenChange(true);
    } else if (form.state.isSubmitting) {
      return;
    } else if (!form.state.isDefaultValue) {
      setConfirming(true);
    } else {
      onOpenChange(false);
    }
  };
  const content = (
    <form
      className="flex min-h-0 flex-1 flex-col"
      onSubmit={(e) => {
        setNotice(undefined);
        void onFormSubmit(form, (error) => void handleConflict(error))(e).finally(() => setSettled((n) => n + 1));
      }}
    >
      <div className={kind === "drawer" ? "flex flex-col gap-4 border-b p-6 pr-12 pb-4" : "flex flex-col gap-4 p-6 pr-12 pb-4"}>
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          {description && <DialogDescription>{description}</DialogDescription>}
        </DialogHeader>
        <FormError message={notice} />
      </div>
      <div
        ref={body}
        data-slot="form-body"
        className={`@container flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-6 ${kind === "drawer" ? "py-4" : "pb-4"}`}
      >
        {loading ? <p className="text-sm text-muted-foreground">加载中…</p> : children}
      </div>
      <form.AppForm>
        {kind === "dialog" ? (
          <div className="px-6 pt-2 pb-6">
            <SubmitButton disabled={loading}>{submitText}</SubmitButton>
          </div>
        ) : (
          <div data-slot="form-footer" className="flex justify-end gap-2 border-t px-6 py-4">
            <CancelButton onClick={() => changeOpen(false)} />
            <SubmitButton className="min-w-24" disabled={loading}>
              {submitText}
            </SubmitButton>
          </div>
        )}
        <CloseButton />
      </form.AppForm>
    </form>
  );

  return (
    <Dialog open={open} onOpenChange={changeOpen}>
      <DialogTrigger render={trigger} />
      {kind === "dialog" ? (
        <DialogContent className="flex max-h-[calc(100dvh-2rem)] flex-col gap-0 p-0" showCloseButton={false}>
          {content}
        </DialogContent>
      ) : (
        <DrawerContent>{content}</DrawerContent>
      )}
      <AlertDialog open={open && confirming} onOpenChange={setConfirming}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>放弃未保存的修改？</AlertDialogTitle>
            <AlertDialogDescription>关闭后，这次填写的内容不会保存。</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>继续编辑</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={() => {
                setConfirming(false);
                onOpenChange(false);
              }}
            >
              放弃修改
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </Dialog>
  );
}

// DrawerContent 是从右侧滑出的面板：小屏占满宽度，sm 以上固定 672px，撑满视口高度。遮罩比对话框浅、
// 不模糊，让背后的列表或详情仍然看得清。不用 ui/sheet：它的遮罩样式不能从外面改。
function DrawerContent({ children }: { children: ReactNode }) {
  return (
    <DialogPortal>
      <DialogOverlay className="bg-black/5 supports-backdrop-filter:backdrop-blur-none" />
      <DialogPrimitive.Popup
        data-slot="form-drawer"
        className="fixed inset-y-0 right-0 z-50 flex h-full w-full flex-col border-l bg-popover text-sm text-popover-foreground shadow-lg outline-none transition duration-200 ease-in-out data-ending-style:translate-x-10 data-ending-style:opacity-0 data-starting-style:translate-x-10 data-starting-style:opacity-0 sm:max-w-2xl"
      >
        {children}
      </DialogPrimitive.Popup>
    </DialogPortal>
  );
}

// CancelButton、CloseButton 在提交进行中不可用：这时容器也不接受关闭。
function CancelButton({ onClick }: { onClick: () => void }) {
  const form = useFormContext();
  return (
    <form.Subscribe selector={(s) => s.isSubmitting}>
      {(submitting) => (
        <Button type="button" variant="outline" disabled={submitting} onClick={onClick}>
          取消
        </Button>
      )}
    </form.Subscribe>
  );
}

function CloseButton() {
  const form = useFormContext();
  return (
    <form.Subscribe selector={(s) => s.isSubmitting}>
      {(submitting) => (
        <DialogClose disabled={submitting} render={<Button variant="ghost" className="absolute top-4 right-4" size="icon-sm" />}>
          <XIcon />
          <span className="sr-only">关闭</span>
        </DialogClose>
      )}
    </form.Subscribe>
  );
}

// revealInvalid 把第一个出错的字段（字段组件出错时带 data-invalid）滚到视口中间，并聚焦它的输入控件：
// 出错的控件带 aria-invalid；没有时用标签指向的控件。不取字段里第一个可聚焦的元素，那是标题旁的 ⓘ。
function revealInvalid(body: HTMLElement | null) {
  const field = body?.querySelector<HTMLElement>("[data-invalid]");
  if (!field) return;
  field.scrollIntoView?.({ block: "center" });
  const labelled = field.querySelector("label[for]")?.getAttribute("for");
  const control = field.querySelector<HTMLElement>("[aria-invalid=true]") ?? (labelled ? document.getElementById(labelled) : null);
  control?.focus({ preventScroll: true });
}

// useFormOpen 是 FormDialog / FormDrawer 的开关状态：onSubmit 里成功后调 close()。
export function useFormOpen() {
  const [open, setOpen] = useState(false);
  return { open, onOpenChange: setOpen, close: () => setOpen(false) };
}

// DescriptionList 是详情页的"标签：值"列表，标签列固定宽度。
export function DescriptionList({ children }: { children: ReactNode }) {
  return <dl className="divide-y">{children}</dl>;
}

export function DescriptionItem({ label, children }: { label: ReactNode; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[8rem_1fr] gap-2 py-1.5 text-sm">
      <dt className="text-muted-foreground">{label}</dt>
      <dd>{children}</dd>
    </div>
  );
}
