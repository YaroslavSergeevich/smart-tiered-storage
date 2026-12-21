import assert from 'node:assert/strict';
import { test } from 'node:test';
import { catalogDefaults, catalogPath, fileDate, fileSize, nameMatches } from '../src/api/catalog.ts';

test('корень не отправляет пустой идентификатор и незаданные фильтры', () => {
  const url = new URL(catalogPath(undefined, '', 1, catalogDefaults), 'http://localhost');
  assert.equal(url.pathname, '/folders/contents');
  assert.deepEqual(Object.fromEntries(url.searchParams), { page: '1', sort: 'name' });
});

test('вложенная папка сохраняет страницу, сортировку и все три точных фильтра', () => {
  const id = '1f27c140-1285-4930-b764-54fd8b32d2d8';
  const url = new URL(catalogPath(id, '', 3, {
    sort: 'date', fileType: 'application/vnd.test+json', storage: 'HDD', priority: 'high',
  }), 'http://localhost');
  assert.equal(url.pathname, '/folders/contents');
  assert.deepEqual(Object.fromEntries(url.searchParams), {
    page: '3', sort: 'date', folder_id: id,
    file_type: 'application/vnd.test+json', storage: 'HDD', priority: 'high',
  });
});

test('глобальный поиск кодирует литеральный токен и исключает фильтры папки', () => {
  const url = new URL(catalogPath('selected-folder', 'ЧЁ%_&+#', 2, {
    sort: 'date', fileType: 'text/plain', storage: 'SSD', priority: 'low',
  }), 'http://localhost');
  assert.equal(url.pathname, '/files/search');
  assert.deepEqual(Object.fromEntries(url.searchParams), { q: 'ЧЁ%_&+#', page: '2', sort: 'date' });
});

test('подсветка находит кириллицу и расширение без учёта регистра, сохраняя оригинал', () => {
  const name = '📝 Отчёт_ЧЁ.PDF';
  assert.deepEqual(nameMatches(name, 'чё'), [
    { text: '📝 От', match: false },
    { text: 'чё', match: true },
    { text: 'т_', match: false },
    { text: 'ЧЁ', match: true },
    { text: '.PDF', match: false },
  ]);
  assert.deepEqual(nameMatches(name, 'pdf'), [
    { text: '📝 Отчёт_ЧЁ.', match: false },
    { text: 'PDF', match: true },
  ]);
});

test('подсветка сохраняет специальные символы как текст', () => {
  const name = '<заметка> %_ [a+b].txt';
  for (const token of ['%_', '[a+b].', '<заметка>']) {
    const fragments = nameMatches(name, token);
    assert.equal(fragments.map(({ text }) => text).join(''), name);
    assert.deepEqual(fragments.filter(({ match }) => match).map(({ text }) => text), [token]);
  }
  for (const token of ['', '.*', '[a-b]', '%x']) {
    assert.deepEqual(nameMatches(name, token), [{ text: name, match: false }]);
  }
});

test('подсветка различает две строчные формы сигмы как lower и strpos', () => {
  assert.deepEqual(nameMatches('Σ_ς_σ.txt', 'σ'), [
    { text: 'Σ', match: true },
    { text: '_ς_', match: false },
    { text: 'σ', match: true },
    { text: '.txt', match: false },
  ]);
});

test('подсветка сохраняет границы совпадений рядом с İ и эмодзи', () => {
  assert.deepEqual(nameMatches('İ📝i_İ.txt', 'İ'), [
    { text: 'İ', match: true },
    { text: '📝', match: false },
    { text: 'i', match: true },
    { text: '_', match: false },
    { text: 'İ', match: true },
    { text: '.txt', match: false },
  ]);
  assert.deepEqual(nameMatches('İ📝Файл.txt', 'файл'), [
    { text: 'İ📝', match: false },
    { text: 'Файл', match: true },
    { text: '.txt', match: false },
  ]);
});

test('размер строкой отображается точно и время единообразно в UTC', () => {
  assert.deepEqual(fileSize('9007199254740993').match(/\d/g), [...'9007199254740993']);
  assert.match(fileDate('2025-02-01T23:15:00-02:00', true), /02\.02\.\d+,? 01:15/);
});
