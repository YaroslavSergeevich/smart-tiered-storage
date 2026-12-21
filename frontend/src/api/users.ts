import type { Profile } from './client';
import type { Page, Priority, Tier } from './transfers';

export type Statistics = {
  file_count: number;
  total_bytes: string;
  used_bytes: string;
  by_storage: Record<Tier, string>;
  by_priority: Record<Priority, string>;
};

export type User = Profile & { used_bytes: string };
export type UserPage = Page<User> & { users_total: number };

export const roles = { user: 'Пользователь', admin: 'Администратор' };

export const userSorts = {
  registered_desc: 'Сначала новые',
  display_name_asc: 'Имя по возрастанию',
  display_name_desc: 'Имя по убыванию',
  login_asc: 'Логин по возрастанию',
  login_desc: 'Логин по убыванию',
  used_asc: 'Занятый объём по возрастанию',
  used_desc: 'Занятый объём по убыванию',
};
