import { api } from "@/api/client";
import { ApiError, call } from "@/api/errors";
import type { components } from "@/api/schema";

export type UploadedFile = components["schemas"]["File"];

// uploadFile 是员工上传的三步：申请上传 → 浏览器把文件直传到对象存储（不带 cookie）→ 确认发布。purpose 是业务模块
// 声明的用途，决定允许的类型、大小和需要的权限；返回的 id 交给业务接口写进内容，公开文件带 url。
export async function uploadFile(purpose: string, file: File): Promise<UploadedFile> {
  const up = await call(api.POST("/files/uploads", { body: { purpose, content_type: file.type, size: file.size, filename: file.name } }));
  const form = new FormData();
  for (const [name, value] of Object.entries(up.upload.fields)) form.append(name, value);
  // 文件必须是最后一个字段：对象存储忽略文件之后的字段。
  form.append("file", file);
  let res: Response;
  try {
    res = await fetch(up.upload.url, { method: "POST", body: form, credentials: "omit" });
  } catch {
    throw new ApiError(0, "file_direct_upload_failed", "上传失败，请检查网络后重试");
  }
  if (!res.ok) throw new ApiError(res.status, "file_direct_upload_failed", `上传失败（${res.status}），请重试`);
  return call(api.POST("/files/{id}/complete", { params: { path: { id: up.file_id } } }));
}
