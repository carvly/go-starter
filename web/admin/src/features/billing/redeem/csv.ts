function csvCell(value: string) {
  return `"${value.replaceAll('"', '""')}"`;
}

export function redeemCSV(codes: string[]) {
  return `\uFEFFcode\r\n${codes.map(csvCell).join("\r\n")}\r\n`;
}

export function downloadRedeemCSV(name: string, codes: string[]) {
  const url = URL.createObjectURL(new Blob([redeemCSV(codes)], { type: "text/csv;charset=utf-8" }));
  const link = document.createElement("a");
  link.href = url;
  link.download = `${name.replaceAll(/[\\/:*?"<>|]/g, "_")}.csv`;
  document.body.appendChild(link);
  link.click();
  link.remove();
  URL.revokeObjectURL(url);
}
