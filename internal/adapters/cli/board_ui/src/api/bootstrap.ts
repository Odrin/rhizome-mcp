import {
  decodeBoard,
  decodeIssue,
  decodeSearch,
  object,
  string,
  type BoardDTO,
  type IssueDTO,
  type SearchDTO,
} from './decoders';

export type Bootstrap =
  | { v: 1; page: 'board'; etag: string; data: BoardDTO }
  | { v: 1; page: 'issue'; etag: string; data: IssueDTO }
  | { v: 1; page: 'search'; etag: null; data: SearchDTO };

export function decodeBootstrap(value: unknown): Bootstrap {
  const envelope = object(value);
  if (envelope.v !== 1 || !['board', 'issue', 'search'].includes(string(envelope.page))) {
    throw new Error('unsupported bootstrap');
  }
  if (envelope.etag !== null &&
    (typeof envelope.etag !== 'string' || !/^".+"$/.test(envelope.etag))) {
    throw new Error('invalid etag');
  }
  const page = envelope.page as Bootstrap['page'];
  if ((page === 'search') !== (envelope.etag === null)) throw new Error('invalid page etag');
  if (page === 'search') {
    return { v: 1, page, etag: null, data: decodeSearch(envelope.data) };
  }
  const etag = envelope.etag as string;
  return page === 'board'
    ? { v: 1, page, etag, data: decodeBoard(envelope.data) }
    : { v: 1, page, etag, data: decodeIssue(envelope.data) };
}

export function readBootstrap(document: Document): Bootstrap {
  const seed = document.querySelector('#board-bootstrap');
  if (!(seed instanceof HTMLTemplateElement)) throw new Error('missing bootstrap');
  return decodeBootstrap(JSON.parse(seed.content.textContent ?? ''));
}
