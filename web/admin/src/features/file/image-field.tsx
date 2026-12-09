import { ImageUp, X } from "lucide-react";
import { type ReactNode, useId, useRef, useState } from "react";

import { ApiError } from "@/api/errors";

import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldError } from "@/components/ui/field";
import { uploadFile } from "./upload";

import { FieldTitle, useFieldContext } from "@/components/form/fields";

type ImageFieldProps = {
  label: string;
  description?: ReactNode;
  tip?: ReactNode;
  // purpose 是业务模块声明的上传用途（如 cms_picture），决定允许的类型、大小和需要的权限。
  purpose: string;
  // url 是字段当前初始值（已保存的 file_id）对应的图片地址，编辑已有内容时传入，只用于预览。
  url?: string;
  accept?: string;
};

// ImageField 是图片上传：选中文件后立即上传，字段的值是上传完成后的文件 ID（空字符串表示没有图片），提交时交给业务接口。
// 上传失败的提示显示在字段下方。
export function ImageField({
  label,
  description,
  tip,
  purpose,
  url,
  accept = "image/png,image/jpeg,image/webp,image/gif",
}: ImageFieldProps) {
  const field = useFieldContext<string>();
  const inputId = useId();
  const input = useRef<HTMLInputElement>(null);
  // 预览跟着字段的值走：值是本次上传的文件时用它的地址，否则是已保存的图片（url），空值没有预览。表单被重置、父组件
  // 换了 url 时预览随之变化，不会显示一张图却提交另一个 file_id。
  const [uploaded, setUploaded] = useState<{ id: string; url?: string }>();
  const value = field.state.value;
  const preview = value === "" ? undefined : value === uploaded?.id ? uploaded.url : url;
  const [uploading, setUploading] = useState(false);
  const [uploadError, setUploadError] = useState<string>();
  const errors = field.state.meta.isTouched ? field.state.meta.errors : [];
  const messages = [
    ...(uploadError ? [{ message: uploadError }] : []),
    ...errors.map((e) => (typeof e === "string" ? { message: e } : (e as { message?: string }))),
  ];

  const pick = async (file: File | undefined) => {
    if (!file) return;
    setUploading(true);
    setUploadError(undefined);
    try {
      const f = await uploadFile(purpose, file);
      setUploaded({ id: f.id, url: f.url });
      field.handleChange(f.id);
    } catch (e) {
      if (!(e instanceof ApiError)) throw e;
      setUploadError(e.message);
    } finally {
      setUploading(false);
      if (input.current) input.current.value = "";
    }
  };
  const clear = () => {
    field.handleChange("");
    setUploadError(undefined);
  };

  return (
    <Field data-invalid={messages.length > 0 || undefined}>
      <FieldTitle label={label} tip={tip} htmlFor={inputId} />
      <div className="flex items-center gap-3">
        {preview && <img src={preview} alt={label} className="size-20 rounded-md border object-cover" />}
        <Button type="button" variant="outline" disabled={uploading} onClick={() => input.current?.click()}>
          <ImageUp />
          {uploading ? "上传中…" : value === "" ? "选择图片" : "更换图片"}
        </Button>
        {value !== "" && !uploading && (
          <Button type="button" variant="ghost" size="icon-sm" aria-label="移除图片" onClick={clear}>
            <X />
          </Button>
        )}
        <input
          id={inputId}
          ref={input}
          type="file"
          accept={accept}
          className="hidden"
          onChange={(e) => void pick(e.target.files?.[0])}
          onBlur={field.handleBlur}
        />
      </div>
      {description && <FieldDescription>{description}</FieldDescription>}
      {messages.length > 0 && <FieldError errors={messages} />}
    </Field>
  );
}
