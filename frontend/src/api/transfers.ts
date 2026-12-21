import { request, responseData } from './client';

export type Folder = { folder_id: string; name: string };
export type Page<T> = { items: T[]; page: number; page_size: number; total: number };
export type Tier = 'HDD' | 'SSD';
export type Priority = 'low' | 'medium' | 'high';
export type Disk = { type: Tier; is_enabled: boolean; available: boolean; free_bytes: string };
export type UploadOptions = { duplicate: false; storages: Disk[]; priorities: Priority[] };
export type FileEntry = { kind: 'file'; file_id: string; name: string; size_bytes: string };
type UploadedFile = { duplicate: boolean; file: FileEntry };
type CheckResult = (UploadedFile & { duplicate: true }) | UploadOptions;
export type UploadMetadata = { name: string; size_bytes: string; folder_id: string | null; hash: string };

export function checkFile(metadata: UploadMetadata, signal: AbortSignal) {
  return request<CheckResult>('/files/check', { method: 'POST', body: metadata, signal });
}

export async function uploadFile(file: File, metadata: UploadMetadata, storage: Tier, priority: Priority,
  progress: (percent: number) => void, signal: AbortSignal) {
  const form = new FormData();
  form.append('metadata', JSON.stringify({ ...metadata, storage, priority }));
  form.append('file', file);
  const xhr = await transfer('POST', '/files/upload', 'text', progress, form, signal);
  const result = responseData<UploadedFile>(xhr.status, parseJSON(xhr.response as string));
  if (xhr.status !== 201 || typeof result?.duplicate !== 'boolean' || !result.file?.file_id) {
    throw new Error('Сервер вернул неожиданный ответ.');
  }
  return result;
}

export async function downloadFile(id: string, name: string, progress: (percent: number) => void): Promise<void> {
  const xhr = await transfer('GET', `/files/${encodeURIComponent(id)}/download`, 'blob', progress);
  const blob: Blob = xhr.response;
  if (xhr.status !== 200) {
    responseData(xhr.status, blob && parseJSON(await blob.text()));
    throw new Error('Сервер вернул неожиданный ответ.');
  }
  const size = xhr.getResponseHeader('Content-Length');
  if (xhr.getResponseHeader('Content-Type') !== 'application/octet-stream') {
    throw new Error('Сервер вернул неожиданный ответ.');
  }
  if (!blob || (size !== null && blob.size !== Number(size))) {
    throw new Error('Файл получен не полностью.');
  }
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = name;
  document.body.append(link);
  try {
    link.click();
    progress(100);
  } finally {
    link.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  }
}

function transfer(method: 'GET' | 'POST', path: string, responseType: XMLHttpRequestResponseType,
  progress: (percent: number) => void, body?: FormData, signal?: AbortSignal) {
  const xhr = new XMLHttpRequest();
  const abort = () => xhr.abort();
  return new Promise<XMLHttpRequest>((resolve, reject) => {
    signal?.throwIfAborted();
    const target = method === 'POST' ? xhr.upload : xhr;
    target.onprogress = (event) => {
      if (event.lengthComputable && event.total > 0) {
        progress(Math.min(99, Math.floor(event.loaded * 100 / event.total)));
      }
    };
    xhr.onload = () => resolve(xhr);
    xhr.onerror = () => reject(new Error('Связь с сервером прервана.'));
    xhr.onabort = () => reject(new DOMException('Передача отменена.', 'AbortError'));
    xhr.open(method, `/api/v1${path}`);
    xhr.responseType = responseType;
    signal?.addEventListener('abort', abort, { once: true });
    xhr.send(body);
  }).finally(() => signal?.removeEventListener('abort', abort));
}

function parseJSON(value: string): unknown {
  try {
    return JSON.parse(value);
  } catch {
    return undefined;
  }
}
