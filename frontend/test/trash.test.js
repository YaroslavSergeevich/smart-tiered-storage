import assert from 'node:assert/strict';
import { test } from 'node:test';
import { folderFiles, matchesFilters } from '../src/api/catalog.ts';

test('выбор всех файлов проходит страницы без фильтров и учитывает скрытые строки', async () => {
  const settings = { sort: 'date', fileType: 'text/plain', storage: 'SSD', priority: 'high' };
  const visible = { kind: 'file', file_id: 'visible', file_type: 'text/plain', storage: 'SSD', priority: 'high' };
  const otherType = { ...visible, file_id: 'type', file_type: 'application/json' };
  const otherDisk = { ...visible, file_id: 'disk', storage: 'HDD' };
  const otherPriority = { ...visible, file_id: 'priority', priority: 'low' };
  const pages = [[{ kind: 'folder', folder_id: 'folder' }, visible, otherType], [otherDisk, otherPriority]];
  const calls = [];
  const result = await folderFiles('current', settings, async (path) => {
    const url = new URL(path, 'http://localhost');
    assert.equal(url.pathname, '/folders/contents');
    calls.push(Object.fromEntries(url.searchParams));
    return { total: 5, page_size: 3, items: pages[calls.length - 1] };
  });
  assert.deepEqual(calls, [
    { folder_id: 'current', page: '1', sort: 'date' },
    { folder_id: 'current', page: '2', sort: 'date' },
  ]);
  assert.deepEqual([...result.keys()], ['file-visible', 'file-type', 'file-disk', 'file-priority']);
  assert.deepEqual([...result.values()].filter((file) => !matchesFilters(file, settings)), [
    otherType, otherDisk, otherPriority,
  ]);
});
