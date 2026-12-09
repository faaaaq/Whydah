import { useState } from "react";
import { api, useApi, useMutate, type LibraryItem } from "../api.js";
import { navigate } from "../App.js";
import { IconPlus } from "../components/icons.js";
import { Badge, ConfirmDialog, Empty, Loading, Modal, PageHead, Panel, useToast } from "../components/ui.js";

interface Collection {
  id: string;
  name: string;
  description: string | null;
  rules: { kinds?: string[]; yearFrom?: number; yearTo?: number; tags?: string[]; genres?: string[]; studios?: string[]; minRating?: number; monitored?: boolean } | null;
  itemCount: number;
  posters: string[];
}

export function CollectionsPage({ canManage = true }: { canManage?: boolean }) {
  const toast = useToast();
  const collections = useApi<Collection[]>(["collections"], "/collections");
  const [creating, setCreating] = useState(false);
  const [open, setOpen] = useState<Collection | null>(null);
  const [removing, setRemoving] = useState<Collection | null>(null);
  const [form, setForm] = useState({ name: "", description: "", kinds: "movie,series,anime", yearFrom: "", yearTo: "", tags: "", genres: "", studios: "", minRating: "" });
  const create = useMutate(async () => api("/collections", {
    method: "POST",
    body: {
      name: form.name,
      description: form.description || null,
      rules: {
        kinds: form.kinds.split(",").map((kind) => kind.trim()).filter(Boolean),
        yearFrom: form.yearFrom ? Number(form.yearFrom) : undefined,
        yearTo: form.yearTo ? Number(form.yearTo) : undefined,
        tags: form.tags.split(",").map((tag) => tag.trim()).filter(Boolean),
        genres: form.genres.split(",").map((genre) => genre.trim()).filter(Boolean),
        studios: form.studios.split(",").map((studio) => studio.trim()).filter(Boolean),
        minRating: form.minRating ? Number(form.minRating) : undefined,
      },
    },
  }), {
    invalidate: [["collections"]],
    onSuccess: () => { setCreating(false); setForm({ name: "", description: "", kinds: "movie,series,anime", yearFrom: "", yearTo: "", tags: "", genres: "", studios: "", minRating: "" }); toast("ok", "Collection created"); },
    onError: (e) => toast("error", e.message),
  });
  const remove = useMutate(async (id: string) => api(`/collections/${id}`, { method: "DELETE" }), { invalidate: [["collections"]], onSuccess: () => { setRemoving(null); toast("ok", "Collection removed"); } });

  return (
    <>
      <PageHead title="Collections" sub="Manual and rule-based groups across Movies, TV Shows and Anime" actions={canManage ? <button className="btn primary" onClick={() => setCreating(true)}><IconPlus size={14} /> New collection</button> : undefined} />
      {collections.isLoading ? <Loading rows={3} /> : (collections.data ?? []).length === 0 ? (
        <Empty title="No collections yet">{canManage ? "Create a collection and add titles manually or with simple rules." : "There are no collections yet."}</Empty>
      ) : (
        <div className="grid cols-3">
          {collections.data!.map((collection) => (
            <Panel key={collection.id} title={collection.name} actions={canManage ? <button className="btn sm ghost" onClick={() => setRemoving(collection)}>Remove</button> : undefined}>
              <button className="collection-card" onClick={() => setOpen(collection)}>
                {collection.posters.length > 0 && (
                  <span className="collection-poster-grid">
                    {collection.posters.map((poster) => <img key={poster} src={poster} alt="" loading="lazy" />)}
                  </span>
                )}
                <span className="collection-count">{collection.itemCount}</span>
                <span className="small muted">{collection.itemCount === 1 ? "title" : "titles"}</span>
                {collection.description && <span className="small dim collection-description">{collection.description}</span>}
                {collection.rules && (
                  <span className="row" style={{ gap: 5, flexWrap: "wrap", marginTop: 6 }}>
                    {collection.rules.kinds?.map((kind) => <Badge key={kind}>{kind}</Badge>)}
                    {collection.rules.yearFrom && <Badge>{collection.rules.yearFrom}+</Badge>}
                    {collection.rules.tags?.map((tag) => <Badge key={tag}>{tag}</Badge>)}
                  </span>
                )}
              </button>
            </Panel>
          ))}
        </div>
      )}
      {canManage && creating && (
        <Modal title="New collection" onClose={() => setCreating(false)} footer={<><button className="btn" onClick={() => setCreating(false)}>Cancel</button><button className="btn primary" disabled={!form.name} onClick={() => create.mutate(undefined)}>Create</button></>}>
          <div className="field"><label>Name</label><input className="input" autoFocus value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} /></div>
          <div className="field"><label>Description</label><input className="input" value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} /></div>
          <div className="form-row">
            <div className="field"><label>Kinds</label><input className="input" placeholder="movie,series,anime" value={form.kinds} onChange={(e) => setForm({ ...form, kinds: e.target.value })} /></div>
            <div className="field"><label>Tags</label><input className="input" placeholder="christmas, 4k" value={form.tags} onChange={(e) => setForm({ ...form, tags: e.target.value })} /></div>
          </div>
          <div className="form-row">
            <div className="field"><label>Genres</label><input className="input" placeholder="Action, Drama" value={form.genres} onChange={(e) => setForm({ ...form, genres: e.target.value })} /></div>
            <div className="field"><label>Studios / networks</label><input className="input" placeholder="A24, HBO" value={form.studios} onChange={(e) => setForm({ ...form, studios: e.target.value })} /></div>
            <div className="field"><label>Minimum rating</label><input className="input" type="number" step="0.1" value={form.minRating} onChange={(e) => setForm({ ...form, minRating: e.target.value })} /></div>
          </div>
          <div className="form-row">
            <div className="field"><label>From year</label><input className="input" type="number" value={form.yearFrom} onChange={(e) => setForm({ ...form, yearFrom: e.target.value })} /></div>
            <div className="field"><label>To year</label><input className="input" type="number" value={form.yearTo} onChange={(e) => setForm({ ...form, yearTo: e.target.value })} /></div>
          </div>
          <span className="hint">Rules are optional. Manual additions can be made from any item page.</span>
        </Modal>
      )}
      {open && <CollectionDetail collection={open} onClose={() => setOpen(null)} />}
      {removing && <ConfirmDialog title={`Remove ${removing.name}?`} message="The collection is removed; library items and files are untouched." confirmLabel="Remove collection" onConfirm={() => remove.mutate(removing.id)} onCancel={() => setRemoving(null)} />}
    </>
  );
}

function CollectionDetail({ collection, onClose }: { collection: Collection; onClose: () => void }) {
  const data = useApi<{ collection: Collection; items: LibraryItem[] }>(["collection", collection.id], `/collections/${collection.id}`);
  return (
    <Modal title={collection.name} onClose={onClose} wide footer={<button className="btn" onClick={onClose}>Close</button>}>
      {data.isLoading ? <Loading rows={3} /> : (data.data?.items ?? []).length === 0 ? <Empty title="Empty collection">Add titles from their item pages.</Empty> : (
        <div className="poster-grid">
          {data.data!.items.map((item) => {
            const poster = (item.images ?? []).find((image: { type: string }) => image.type === "poster")?.url;
            return (
              <button key={item.id} className="poster" onClick={() => navigate(`/${item.kind === "movie" ? "movies" : item.kind === "anime" ? "anime" : "series"}/${item.id}`)}>
                {poster ? <img src={poster} alt="" loading="lazy" /> : <div className="placeholder">{item.title}</div>}
                <div className="poster-meta"><div className="poster-title truncate">{item.title}</div></div>
              </button>
            );
          })}
        </div>
      )}
    </Modal>
  );
}

export function AddToCollectionModal({ itemId, onClose }: { itemId: string; onClose: () => void }) {
  const toast = useToast();
  const collections = useApi<Collection[]>(["collections"], "/collections");
  const add = useMutate(async (id: string) => api(`/collections/${id}/items`, { method: "POST", body: { itemIds: [itemId] } }), {
    invalidate: [["collections"], ["collection"]],
    onSuccess: () => { toast("ok", "Added to collection"); onClose(); },
    onError: (e) => toast("error", e.message),
  });
  return (
    <Modal title="Add to collection" onClose={onClose} footer={<button className="btn" onClick={onClose}>Close</button>}>
      {collections.isLoading ? <Loading rows={2} /> : (collections.data ?? []).length === 0 ? <Empty title="No collections">Create one on the Collections page first.</Empty> : (
        <div className="list">
          {collections.data!.map((collection) => (
            <button key={collection.id} className="list-row" style={{ background: "none", border: 0, width: "100%", color: "inherit", cursor: "pointer" }} onClick={() => add.mutate(collection.id)} disabled={add.isPending}>
              <span style={{ flex: 1, textAlign: "left" }}>{collection.name}</span>
              <Badge>{collection.itemCount}</Badge>
            </button>
          ))}
        </div>
      )}
    </Modal>
  );
}
