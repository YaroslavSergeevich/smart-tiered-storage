import type { Page, Tier } from './transfers';

export type ActionLogPage = Page<{
  action_id: string;
  occurred_at: string;
  actor_type: 'user' | 'system';
  user_id: string | null;
  login: string | null;
  display_name: string | null;
  owner_id: string | null;
  owner_login: string | null;
  owner_display_name: string | null;
  file_id: string | null;
  event_type: string;
  source_storage: Tier | null;
  target_storage: Tier | null;
  details: Record<string, unknown> | null;
}>;

export const actionActors = { user: 'Пользователь', system: 'Система' };
export const actionResults = { success: 'Успешно', error: 'Ошибка', skipped: 'Пропущено' };
export const actionEvents: Readonly<Record<string, string>> = {
  user_registered: 'Регистрация',
  user_login: 'Вход',
  user_logout: 'Выход',
  profile_updated: 'Изменение профиля',
  folder_created: 'Создание папки',
  folder_renamed: 'Переименование папки',
  folder_moved: 'Перемещение папки',
  folder_deleted: 'Перенос папки в корзину',
  folder_restored: 'Восстановление папки',
  file_uploaded: 'Загрузка файла',
  file_duplicate_detected: 'Обнаружение дубликата',
  file_moved: 'Перемещение файла',
  file_deleted: 'Перенос файла в корзину',
  file_restored: 'Восстановление файла',
  file_used: 'Скачивание файла',
  trash_emptied: 'Очистка корзины',
  file_renamed: 'Переименование файла',
  file_priority_changed: 'Изменение приоритета',
  user_role_changed: 'Изменение роли',
  setting_updated: 'Изменение настройки',
  storage_updated: 'Изменение хранилища',
  migration_manual_requested: 'Ручная команда переноса',
  cleanup_started: 'Начало очистки объектов',
  cleanup_completed: 'Завершение очистки объектов',
  cleanup_failed: 'Сбой очистки объектов',
  orphan_object_detected: 'Объект без ссылок обнаружен',
  orphan_object_deleted: 'Объект без ссылок удалён',
  trash_file_purged: 'Окончательное удаление файла',
  trash_folder_purged: 'Окончательное удаление папки',
  migration_started: 'Начало прохода переноса',
  migration_completed: 'Завершение прохода переноса',
  migration_failed: 'Сбой прохода переноса',
  object_migrated: 'Перенос объекта',
  object_migration_skipped: 'Перенос объекта пропущен',
  migration_signal_ignored: 'Сигнал переноса пропущен',
};
