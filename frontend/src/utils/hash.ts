export async function hashFile(file: File, signal: AbortSignal): Promise<string> {
  signal.throwIfAborted();
  if (!globalThis.crypto?.subtle) {
    throw new Error('Браузер не поддерживает вычисление SHA-256 на этом адресе.');
  }
  let bytes: ArrayBuffer;
  try {
    bytes = await file.arrayBuffer();
  } catch {
    throw new Error('Не удалось прочитать файл. Выберите его снова, если он был перемещён.');
  }
  signal.throwIfAborted();
  const digest = await crypto.subtle.digest('SHA-256', bytes);
  signal.throwIfAborted();
  return Array.from(new Uint8Array(digest), (byte) => byte.toString(16).padStart(2, '0')).join('');
}
