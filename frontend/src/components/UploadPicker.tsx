import { useRef, useState, type DragEvent } from 'react';
import { UploadDialog } from './UploadDialog';

export function UploadPicker({ onCatalogChange }: { onCatalogChange: () => void }) {
  const input = useRef<HTMLInputElement>(null);
  const picker = useRef<HTMLButtonElement>(null);
  const [batch, setBatch] = useState<File[] | null>(null);
  const [dragging, setDragging] = useState(false);
  const dragDepth = useRef(0);

  function choose(files: FileList) {
    if (files.length) setBatch(Array.from(files));
  }

  function fileDrag(event: DragEvent) {
    if (!event.dataTransfer.types.includes('Files')) return false;
    event.preventDefault();
    return true;
  }

  return (
    <>
      <div className={dragging ? 'transfer-drop dragging' : 'transfer-drop'}
        onDragEnter={(event) => {
          if (fileDrag(event)) {
            dragDepth.current++;
            setDragging(true);
          }
        }}
        onDragOver={(event) => { if (fileDrag(event)) event.dataTransfer.dropEffect = 'copy'; }}
        onDragLeave={() => {
          dragDepth.current = Math.max(0, dragDepth.current - 1);
          if (!dragDepth.current) setDragging(false);
        }}
        onDrop={(event) => {
          if (!fileDrag(event)) return;
          dragDepth.current = 0;
          setDragging(false);
          picker.current?.focus();
          choose(event.dataTransfer.files);
        }}>
        <button ref={picker} className="primary" type="button" onClick={() => input.current?.click()}>Загрузить</button>
        <input ref={input} type="file" multiple hidden onChange={(event) => {
          if (event.currentTarget.files) choose(event.currentTarget.files);
          event.currentTarget.value = '';
        }} />
        <p>Или перетащите файлы сюда</p>
      </div>
      {batch && <UploadDialog files={batch} close={() => setBatch(null)} onCatalogChange={onCatalogChange} />}
    </>
  );
}
