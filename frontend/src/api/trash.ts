export type ItemName = { kind: 'file' | 'folder'; id: string; name: string };
export type RestoreConflict = ItemName & { path: string };
export type TrashItem = RestoreConflict & { deleted_at: string };
export type Restored = { id: string; restored_to_root: boolean };
