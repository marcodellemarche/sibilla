-- The schema the suite drives: notes behind row-level security, a private
-- bucket where a user owns only the objects under its own user id, and notes
-- in the Realtime publication.

create table public.notes (
  id bigint generated always as identity primary key,
  owner uuid not null default auth.uid(),
  body text not null
);

alter table public.notes enable row level security;

create policy notes_select_own on public.notes
  for select to authenticated
  using (owner = auth.uid());

create policy notes_insert_own on public.notes
  for insert to authenticated
  with check (owner = auth.uid());

alter publication supabase_realtime add table public.notes;

insert into storage.buckets (id, name, public)
values ('notes-files', 'notes-files', false)
on conflict (id) do nothing;

create policy notes_files_insert_own on storage.objects
  for insert to authenticated
  with check (bucket_id = 'notes-files' and (storage.foldername(name))[1] = auth.uid()::text);

create policy notes_files_select_own on storage.objects
  for select to authenticated
  using (bucket_id = 'notes-files' and (storage.foldername(name))[1] = auth.uid()::text);
