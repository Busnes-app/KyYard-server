import { afterEach, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { EndpointPage } from './EndpointPage';
import { EMPTY_SPEC } from '../components/ContainerConfigurationForm';

afterEach(() => { cleanup(); vi.unstubAllGlobals(); vi.useRealTimers(); });
const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
const endpoint = { id: 'ep_1', environment_id: 'env-a', name: 'host-1', runtime: 'docker', state: 'active', facts: { hostname: 'h1' }, fingerprint: 'ab'.repeat(32), capabilities: ['docker.containers'], alerts: [], created_at: '' };

it('distinguishes no inventory yet from an empty host', async () => {
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => String(input).endsWith('/inventory') ? json({ error: 'nope' }, 404) : String(input).endsWith('/samples') ? json([]) : json(endpoint)));
  render(<EndpointPage org="a" endpoint="ep_1" />);
  expect(await screen.findByText(/No inventory yet/)).toBeTruthy();
  expect(screen.queryByRole('table')).toBeNull();
});

it('renders a fresh snapshot and flags staleness and truncation', async () => {
  const now = new Date();
  const old = new Date(now.getTime() - 10 * 60 * 1000).toISOString();
  const snapshot = { generation: 7, observed_at: old, engine: { runtime: 'docker', version: '29.7.2', api_version: '1.55', os: 'linux', arch: 'x86_64', kernel: '7', cpus: 8, memory_bytes: 2 ** 31, hostname: 'h1' }, containers: [{ id: 'c1', name: 'web', image: 'nginx:1', image_id: 'i', state: 'running', status: 'Up', created_at: '', ports: [{ host: 8080, container: 80, protocol: 'tcp' }], labels: {}, networks: [], compose_project: 'shop' }], images: [], networks: [], volumes: [], truncated: ['images'] };
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => String(input).endsWith('/inventory') ? json({ endpoint_id: 'ep_1', state: 'active', generation: 7, observed_at: old, received_at: old, snapshot }) : String(input).endsWith('/samples') ? json([{ container_id: 'c1', observed_at: old, cpu_percent: 12.34, memory_bytes: 3 * 2 ** 20, memory_limit: 0, rx_bytes: 0, tx_bytes: 0, pids: 1, restart_count: 3 }]) : json(endpoint)));
  render(<EndpointPage org="a" endpoint="ep_1" />);
  expect(await screen.findByText('12.3% · 3 MiB')).toBeTruthy();
  fireEvent.click(screen.getByRole('button', { name: 'Show details for web' }));
  expect(screen.getByText('cpu 12.3% · mem 3 MiB · 3 restarts')).toBeTruthy();
  const status = await screen.findByText(/^Inventory generation/);
  expect(status.textContent).toContain('generation 7');
  expect(status.textContent).toContain('stale');
  expect(status.textContent).toContain('truncated: images');
  expect(screen.getAllByText(/8080 → 80\/tcp/).length).toBe(2); // the row's summary and the drawer's list
  fireEvent.click(screen.getByRole('button', { name: 'Images' }));
  expect(screen.getByText('No images on this host.')).toBeTruthy();
  fireEvent.click(screen.getByRole('button', { name: 'Details' }));
  expect(screen.getByText('8 CPUs · 2.0 GiB')).toBeTruthy();
});

it('tells no data from zero usage', async () => {
  const snapshot = { generation: 1, observed_at: new Date().toISOString(), engine: { runtime: 'docker', version: '1', api_version: '1', os: 'linux', arch: 'x', kernel: 'k', cpus: 1, memory_bytes: 1, hostname: 'h' }, containers: [{ id: 'c1', name: 'a', image: 'i', image_id: 'i', state: 'running', status: 'Up', created_at: '', ports: [], labels: {}, networks: [] }, { id: 'c2', name: 'b', image: 'i', image_id: 'i', state: 'exited', status: 'Exited', created_at: '', ports: [], labels: {}, networks: [] }, { id: 'c3', name: 'c', image: 'i', image_id: 'i', state: 'running', status: 'Up', created_at: '', ports: [], labels: {}, networks: [] }], images: [], networks: [], volumes: [] };
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => String(input).endsWith('/inventory') ? json({ endpoint_id: 'ep_1', state: 'active', generation: 1, observed_at: snapshot.observed_at, received_at: snapshot.observed_at, snapshot }) : String(input).endsWith('/samples') ? json([{ container_id: 'c3', observed_at: snapshot.observed_at, cpu_percent: -1, memory_bytes: 0, memory_limit: 0, rx_bytes: 0, tx_bytes: 0, pids: 1 }]) : json(endpoint)));
  render(<EndpointPage org="a" endpoint="ep_1" />);
  expect(await screen.findByText('no data')).toBeTruthy(); // running, never sampled
  expect(screen.getAllByText('—').length).toBeGreaterThan(0); // exited container shows a dash
  expect(screen.getByText('0 B')).toBeTruthy(); // first sample: no interval yet (no CPU shown), memory really zero
});

it('says nothing about restarts when the runtime would not say', async () => {
  const now = new Date().toISOString();
  const snapshot = { generation: 2, observed_at: now, engine: { runtime: 'docker', version: '1', api_version: '1', os: 'linux', arch: 'x', kernel: 'k', cpus: 1, memory_bytes: 1, hostname: 'h' }, containers: [{ id: 'c1', name: 'a', image: 'i', image_id: 'i', state: 'running', status: 'Up', created_at: '', ports: [], labels: {}, networks: [] }], images: [], networks: [], volumes: [], truncated: [] };
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => String(input).endsWith('/inventory') ? json({ endpoint_id: 'ep_1', state: 'active', generation: 2, observed_at: now, received_at: now, snapshot }) : String(input).endsWith('/samples') ? json([{ container_id: 'c1', observed_at: now, cpu_percent: 5, memory_bytes: 2 ** 20, memory_limit: 0, rx_bytes: 0, tx_bytes: 0, pids: 1, restart_count: -1 }]) : json({ id: 'ep_1', name: 'h', state: 'active', environment_id: 'env', runtime: 'docker', fingerprint: 'f', alerts: [], capabilities: [] })));
  render(<EndpointPage org="a" endpoint="ep_1" />);
  // A count of zero would be a claim; -1 is the runtime declining to answer.
  expect(await screen.findByText('5.0% · 1 MiB')).toBeTruthy();
});

it('discovers unmanaged projects, filters existing controls, and resets scope on navigation', async () => {
  const now = new Date().toISOString();
  const container = (id: string, name: string, project: string, state = 'running') => ({ id, name, image: 'alpine:3', image_id: 'i', state, status: state, created_at: now, ports: [], labels: {}, networks: [], compose_project: project });
  const containers = [container('c1', 'shop-web', 'shop'), container('c2', 'shop-db', 'shop', 'exited'), container('c3', 'mail-web', 'mail'), container('c4', 'standalone', '')];
  const snapshot = { generation: 1, observed_at: now, engine: { runtime: 'docker', version: '1', api_version: '1', os: 'linux', arch: 'x', kernel: 'k', cpus: 1, memory_bytes: 1, hostname: 'h' }, containers, images: [], networks: [], volumes: [], truncated: ['containers'] };
  const fetcher = vi.fn(async (input: RequestInfo | URL) => String(input).endsWith('/inventory') ? json({ endpoint_id: 'ep_1', generation: 1, observed_at: now, received_at: now, snapshot }) : String(input).endsWith('/samples') || String(input).includes('/commands') ? json([]) : json(endpoint));
  vi.stubGlobal('fetch', fetcher);
  const view = render(<EndpointPage org="a" endpoint="ep_1" />);
  fireEvent.click(screen.getByRole('button', { name: 'Projects' }));
  const projects = await screen.findByRole('region', { name: 'Compose projects' });
  expect(projects.textContent).toContain('Compose projects (2)');
  expect(projects.textContent).toContain('1/2 containers running');
  expect(projects.textContent).toContain('Unmanaged');
  expect(projects.textContent).toContain('counts may be incomplete');
  fireEvent.click(within(projects).getByTitle('shop'));
  fireEvent.click(within(projects).getByRole('button', { name: 'Show containers for shop' }));
  const table = document.getElementById('endpoint-containers');
  if (!table) throw new Error('missing container region');
  expect(table.textContent).toContain('shop-web');
  expect(table.textContent).not.toContain('mail-web');
  expect(table.textContent).not.toContain('standalone');
  await waitFor(() => expect(document.activeElement).toBe(table));
  fireEvent.click(screen.getByRole('button', { name: 'Show all containers' }));
  expect(table.textContent).toContain('standalone');
  fireEvent.click(screen.getByRole('button', { name: 'Projects' }));
  fireEvent.click(within(screen.getByRole('region', { name: 'Compose projects' })).getByRole('button', { name: 'Show containers for shop', hidden: true }));
  view.rerender(<EndpointPage org="a" endpoint="ep_2" />);
  await screen.findByText('mail-web');
  expect(screen.queryByRole('button', { name: 'Show all containers' })).toBeNull();
  expect(document.getElementById('endpoint-containers')?.textContent).toContain('mail-web');
  expect(fetcher.mock.calls.every((call) => call.length === 1)).toBe(true); // discovery only reads inventory
});

it('polls inventory every 30s, keeping the containers table mounted', async () => {
  vi.useFakeTimers();
  try {
    const now = new Date().toISOString();
    const container = { id: 'c1', name: 'web', image: 'nginx:1', image_id: 'i', state: 'running', status: 'Up', created_at: '', ports: [], labels: {}, networks: [] };
    let generation = 2;
    const snapshot = () => ({ generation, observed_at: now, engine: { runtime: 'docker', version: '1', api_version: '1', os: 'linux', arch: 'x', kernel: 'k', cpus: 1, memory_bytes: 1, hostname: 'h' }, containers: [container], images: [], networks: [], volumes: [] });
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => String(input).endsWith('/inventory') ? json({ endpoint_id: 'ep_1', state: 'active', generation, observed_at: now, received_at: now, snapshot: snapshot() }) : String(input).endsWith('/samples') ? json([]) : json(endpoint)));
    render(<EndpointPage org="a" endpoint="ep_1" />);
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(screen.getByText(/^Inventory generation/).textContent).toContain('generation 2');
    const table = screen.getByRole('table');
    generation = 6;
    await act(async () => { await vi.advanceTimersByTimeAsync(30_000); });
    expect(screen.getByText(/^Inventory generation/).textContent).toContain('generation 6');
    expect(screen.getByRole('table')).toBe(table); // same element: the poll refetched in place, it did not unmount
  } finally {
    vi.useRealTimers();
  }
});

// One running container "web" for an organization admin; poll() sets the next inventory answer.
function pollingHost() {
  const now = new Date().toISOString();
  const web = { id: 'c1', name: 'web', image: 'i', image_id: 'i', state: 'running', status: 'Up', created_at: '', ports: [], labels: {}, networks: [] };
  let answer = () => json({ endpoint_id: 'ep_1', state: 'active', generation: 1, observed_at: now, received_at: now, snapshot: { ...terminalSnapshot(now), containers: [web] } });
  const fetcher = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (url === '/api/organizations') return json([{ id: 'a', name: 'Team', role: 'organization_admin' }]);
    if (url.endsWith('/inventory')) return answer();
    return url.endsWith('/samples') || url.includes('/commands') || url.endsWith('/applications') ? json([]) : json(endpoint);
  });
  vi.stubGlobal('fetch', fetcher);
  const polled = () => fetcher.mock.calls.filter(([u]) => /\/(inventory|samples)$/.test(String(u))).length;
  return { now, web, fetcher, polled, poll: (next: () => Response) => { answer = next; } };
}

it('keeps a row\'s controls through a failed poll and a container added ahead', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
  try {
    const host = pollingHost();
    render(<EndpointPage org="a" endpoint="ep_1" />);
    const group = await screen.findByLabelText('Actions for web', { selector: '[role=menu]' });
    const table = screen.getByRole('table');
    const api = { ...host.web, id: 'c0', name: 'api' };
    host.poll(() => json({ endpoint_id: 'ep_1', state: 'active', generation: 2, observed_at: host.now, received_at: host.now, snapshot: { ...terminalSnapshot(host.now), generation: 2, containers: [api, host.web] } }));
    await act(async () => { await vi.advanceTimersByTimeAsync(30_000); });
    await screen.findByText('api');
    // Rows keyed by index would remount web's controls here.
    expect(screen.getByLabelText('Actions for web', { selector: '[role=menu]' })).toBe(group);
    host.poll(() => json({ error: 'boom' }, 500));
    await act(async () => { await vi.advanceTimersByTimeAsync(30_000); });
    expect(screen.queryByRole('table')).toBe(table);
    expect(screen.getByLabelText('Actions for web', { selector: '[role=menu]' })).toBe(group);
    await screen.findByText(/Last refresh failed/);
  } finally {
    vi.useRealTimers();
  }
});

it('stops polling once a polled resource is denied', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
  try {
    const host = pollingHost();
    render(<EndpointPage org="a" endpoint="ep_1" />);
    await screen.findByRole('table');
    host.poll(() => json({ error: 'forbidden' }, 403));
    await act(async () => { await vi.advanceTimersByTimeAsync(30_000); });
    await screen.findByText(/do not have access/);
    const after = host.polled();
    await act(async () => { await vi.advanceTimersByTimeAsync(120_000); });
    expect(host.polled()).toBe(after);
    expect(screen.queryByRole('table')).toBeNull(); // lost access drops the data
  } finally {
    vi.useRealTimers();
  }
});

it('keeps polling through no inventory yet and shows the first report', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
  try {
    const host = pollingHost();
    host.poll(() => json({ error: 'not found' }, 404));
    render(<EndpointPage org="a" endpoint="ep_1" />);
    await screen.findByText(/No inventory yet/);
    await act(async () => { await vi.advanceTimersByTimeAsync(30_000); });
    host.poll(() => json({ endpoint_id: 'ep_1', state: 'active', generation: 1, observed_at: host.now, received_at: host.now, snapshot: { ...terminalSnapshot(host.now), containers: [host.web] } }));
    await act(async () => { await vi.advanceTimersByTimeAsync(30_000); });
    expect(await screen.findByRole('table')).toBeTruthy();
  } finally {
    vi.useRealTimers();
  }
});

it('pages host containers and resets pagination when searching', async () => {
  const now = new Date().toISOString();
  const containers = Array.from({ length: 52 }, (_, i) => ({ id: `c${i}`, name: `container-${i}`, image: 'alpine:3', state: 'running', ports: [] }));
  vi.stubGlobal('fetch', vi.fn(async (url: string) => url.endsWith('/inventory') ? json({ generation: 1, received_at: now, observed_at: now, snapshot: { containers, engine: {}, images: [], networks: [], volumes: [] } }) : url.endsWith('/samples') || url.includes('/commands') ? json([]) : json(endpoint)));
  render(<EndpointPage org="a" endpoint="ep_1" />);
  await screen.findByText('container-0');
  expect(screen.getAllByRole('row')).toHaveLength(26);
  fireEvent.click(screen.getByRole('button', { name: 'Next page' }));
  expect(screen.getByText('container-25')).toBeTruthy();
  fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'container-51' } });
  expect(screen.getByText('container-51')).toBeTruthy();
  expect(screen.getAllByRole('row')).toHaveLength(2);
  fireEvent.change(screen.getByRole('searchbox'), { target: { value: '' } });
  expect(screen.getByText('1–25 of 52')).toBeTruthy();
});

const terminalSnapshot = (now: string) => ({ generation: 1, observed_at: now, engine: { runtime: 'docker', version: '1', api_version: '1', os: 'linux', arch: 'x', kernel: 'k', cpus: 1, memory_bytes: 1, hostname: 'h' }, containers: [{ id: 'c1', name: 'web', image: 'i', image_id: 'i', state: 'running', status: 'Up', created_at: '', ports: [], labels: {}, networks: [] }], images: [], networks: [], volumes: [], truncated: [] });
// organizations answers GET /api/organizations; every other request is a ready host with one running container.
function stubHost(organizations: () => Promise<Response>, ep: object = endpoint) {
  const now = new Date().toISOString();
  const fetcher = vi.fn(async (input: RequestInfo | URL) => String(input) === '/api/organizations' ? organizations() : String(input).endsWith('/inventory') ? json({ endpoint_id: 'ep_1', state: 'active', generation: 1, observed_at: now, received_at: now, snapshot: terminalSnapshot(now) }) : String(input).endsWith('/samples') || String(input).includes('/commands') || String(input).endsWith('/applications') ? json([]) : json(ep));
  vi.stubGlobal('fetch', fetcher);
  return fetcher;
}
async function terminalOffered(org: string, fetcher: ReturnType<typeof stubHost>) {
  render(<EndpointPage org={org} endpoint="ep_1" />);
  await screen.findByLabelText('Actions for web', { selector: '[role=menu]' });
  expect(fetcher).toHaveBeenCalledWith('/api/organizations');
  await new Promise((resolve) => setTimeout(resolve, 0));
  return screen.queryByLabelText('Open terminal for web', { selector: '[role=menuitem]' }) !== null;
}
it.each([['organization_admin', true], ['environment_admin', false], ['operator', false], ['developer', false], ['read_only', false], ['', false]])('offers Terminal to %s: %s', async (role, want) => {
  const fetcher = stubHost(async () => json(role ? [{ id: 'a', name: 'Team', role }] : []));
  expect(await terminalOffered('a', fetcher)).toBe(want);
});
it.each([['a', false], ['b', true]])('uses the role of the page organization %s', async (org, want) => {
  const fetcher = stubHost(async () => json([{ id: 'b', name: 'B', role: 'organization_admin' }, { id: 'a', name: 'A', role: 'read_only' }]));
  expect(await terminalOffered(org, fetcher)).toBe(want);
});
it.each([
  ['pending', () => new Promise<Response>(() => {})],
  ['failed', async () => json({ error: 'boom' }, 500)],
])('hides Terminal while the organizations request is %s', async (_state, organizations) => {
  const fetcher = stubHost(organizations);
  expect(await terminalOffered('a', fetcher)).toBe(false);
});

it('renders a Kubernetes cluster, its mapped applications, filters by namespace and opens pod logs on the pod route', async () => {
  const now = new Date().toISOString();
  const cluster = { ...endpoint, runtime: 'kubernetes', capabilities: ['kubernetes.inventory', 'pod.logs', 'kubernetes.deploy'], cluster_health: 'degraded', deploy_namespaces: ['shop'] };
  const mapped = { id: 'i1', application_id: 'app', endpoint_id: 'ep_1', endpoint_name: 'host-1', project: 'storefront', namespace: 'shop', revision: 1, current_revision: 1, previous_revision: 0, mapping_version: 1, container_count: 0, containers: [] };
  const kubernetes = {
    nodes: [{ name: 'control-1', kubelet_version: 'v1.36.0', os: 'linux', arch: 'amd64', ready: true, roles: ['control-plane'], unschedulable: false }, { name: 'worker-1', kubelet_version: 'v1.36.0', os: 'linux', arch: 'arm64', ready: false, roles: [], unschedulable: true }],
    namespaces: ['kube-system', 'shop'],
    workloads: [{ kind: 'Deployment', namespace: 'shop', name: 'web', desired: 3, ready: 2, updated: 3, images: ['nginx:1.29'], paused: false, application: 'app', instance: 'i1' }, { kind: 'DaemonSet', namespace: 'kube-system', name: 'proxy', desired: 2, ready: 2, updated: 2, images: ['kube-proxy:1'], paused: false }],
    pods: [{ namespace: 'shop', name: 'web-7c9', phase: 'Running', node: 'worker-1', owner_kind: 'Deployment', owner_name: 'web', started_at: now, containers: [{ name: 'web', image: 'nginx:1.29', image_id: '', state: 'running', reason: '', ready: true, restart_count: 2 }, { name: 'log', image: 'busybox:1', image_id: '', state: 'waiting', reason: 'CrashLoopBackOff', ready: false, restart_count: 5 }] },
      { namespace: 'kube-system', name: 'proxy-x', phase: 'Running', node: 'control-1', owner_kind: 'DaemonSet', owner_name: 'proxy', started_at: now, containers: [{ name: 'proxy', image: 'kube-proxy:1', image_id: '', state: 'running', reason: '', ready: true, restart_count: 0 }] }],
    services: [{ namespace: 'shop', name: 'web', type: 'ClusterIP', cluster_ip: '10.96.0.10', ports: ['80/TCP'] }],
    claims: [{ namespace: 'shop', name: 'data', phase: 'Bound', storage_class: 'fast', capacity: '10Gi' }],
  };
  const snapshot = { generation: 3, observed_at: now, engine: { runtime: 'kubernetes', version: 'v1.36.0', api_version: '1.36', os: 'linux', arch: 'amd64', kernel: '', cpus: 0, memory_bytes: 0, hostname: '' }, containers: [], images: [], networks: [], volumes: [], kubernetes, truncated: ['pods'] };
  const requests: string[] = [];
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    requests.push(url);
    if (url.includes('/pods/')) return new Response('ready\n', { status: 200 });
    if (url.endsWith('/inventory')) return json({ endpoint_id: 'ep_1', state: 'active', generation: 3, observed_at: now, received_at: now, snapshot });
    if (url.endsWith('/applications')) return json([mapped]);
    if (url.endsWith('/samples') || url.includes('/commands') || url === '/api/organizations') return json([]);
    return json(cluster);
  }));
  const show = vi.fn(function (this: HTMLDialogElement) { this.open = true; });
  Object.defineProperty(HTMLDialogElement.prototype, 'showModal', { configurable: true, value: show });
  render(<EndpointPage org="a" endpoint="ep_1" />);
  const health = await screen.findByRole('region', { name: 'Cluster health' });
  expect(health.textContent).toContain('Degraded');
  expect(health.textContent).toContain('1 of 2 nodes ready');
  expect(screen.getByText('Cordoned')).toBeTruthy();
  expect(screen.getByText(/^Inventory generation/).textContent).toContain('truncated: pods');
  // No Docker resource or control is rendered for a cluster.
  for (const name of ['Containers', 'Images', 'Networks', 'Volumes', 'Projects']) expect(screen.queryByRole('button', { name })).toBeNull();
  expect(screen.queryByText('Actions')).toBeNull();
  expect(screen.queryByText(/Pull an image/)).toBeNull();
  const applications = screen.getByRole('region', { name: 'Applications' }).textContent;
  expect(applications).toContain('KyYard deploys only to shop');
  expect(applications).toContain('storefront · shop · 0 of 1 Deployments ready');
  // Only an administrator is offered the manifest.
  expect(screen.queryByRole('button', { name: 'Regenerate manifest' })).toBeNull();
  expect(screen.getByText('2/3')).toBeTruthy();
  expect(screen.getByText('proxy-x', { exact: false })).toBeTruthy();
  fireEvent.change(screen.getByRole('combobox', { name: 'Namespace' }), { target: { value: 'shop' } });
  expect(screen.queryByText('kube-system/proxy-x')).toBeNull();
  expect(screen.getByText('7')).toBeTruthy(); // restarts summed across the pod's containers
  fireEvent.click(screen.getByRole('button', { name: 'Logs for shop/web-7c9/web' }));
  const dialog = screen.getByRole('dialog', { name: 'Logs for shop/web-7c9/web' });
  expect(show).toHaveBeenCalledTimes(1);
  fireEvent.click(within(dialog).getByRole('button', { name: 'Load logs' }));
  await waitFor(() => expect(within(dialog).getByText('ready')).toBeTruthy());
  const logURL = requests.find((u) => u.includes('/pods/'));
  expect(logURL?.startsWith('/api/organizations/a/endpoints/ep_1/pods/shop/web-7c9/logs?container=web&tail=200')).toBe(true);
  Reflect.deleteProperty(HTMLDialogElement.prototype, 'showModal');
});

it('lists uptime, IP and health, puts failing containers first and collapses the rest', async () => {
  vi.useFakeTimers({ toFake: ['Date'] });
  vi.setSystemTime(new Date('2026-09-29T10:00:00Z'));
  const now = '2026-09-29T09:59:00Z';
  const id = 'd'.repeat(64);
  const containers = [
    { id, name: 'web', image: 'nginx:1', image_id: 'i', state: 'running', status: 'Up', created_at: '', started_at: '2026-09-29T07:30:00Z', health: 'unhealthy', ports: [], labels: {}, networks: ['bridge'], network_attachments: [{ name: 'bridge', ip: '172.17.0.5' }] },
    { id: 'e'.repeat(64), name: 'old', image: 'redis:7', image_id: 'j', state: 'running', status: 'Up', created_at: '', ports: [], labels: {}, networks: ['bridge'] },
  ];
  const fetcher = vi.fn(async (input: RequestInfo | URL) => { const url = String(input); if (url === '/api/organizations') return json([{ id: 'a', name: 'Team', role: 'operator' }]); if (url.endsWith('/inventory')) return json({ endpoint_id: 'ep_1', state: 'active', generation: 1, observed_at: now, received_at: now, snapshot: { generation: 1, observed_at: now, engine: { runtime: 'docker', version: '29', api_version: '1.55', os: 'linux', arch: 'x86_64', kernel: '7', cpus: 1, memory_bytes: 1, hostname: 'h' }, containers, images: [], networks: [], volumes: [] } }); return url.endsWith('/samples') || url.includes('/commands') || url.endsWith('/applications') ? json([]) : json(endpoint); });
  vi.stubGlobal('fetch', fetcher);
  render(<EndpointPage org="a" endpoint="ep_1" />);
  const [attention, rest] = await screen.findAllByRole('table');
  expect(screen.getByRole('heading', { name: 'Needs attention (1)' })).toBeTruthy();
  const head = within(attention).getAllByRole('columnheader').map((h) => h.textContent);
  expect(head).toEqual(['Details', 'Container', 'State', 'Uptime', 'Ports', 'IP', 'CPU / memory', 'Actions']);
  const [web] = within(attention).getAllByRole('row').slice(1);
  const [old] = within(rest).getAllByRole('row').slice(1);
  expect(within(web).getByRole('link', { name: 'web' }).getAttribute('href')).toBe(`/organizations/a/endpoints/ep_1/containers/${id}`);
  expect(web.textContent).toContain('2h 30m');
  expect(web.textContent).toContain('172.17.0.5');
  expect(within(web).getByText('Unhealthy').getAttribute('data-ky-status')).toBe('danger');
  expect(old.querySelectorAll('td')[3].textContent?.trim()).toBe('—');
  expect(old.querySelectorAll('td')[5].textContent?.trim()).toBe('—');
  const toggle = screen.getByRole('button', { name: 'Other containers (1)' });
  expect(toggle.getAttribute('aria-expanded')).toBe('true');
  fireEvent.click(toggle);
  expect(toggle.getAttribute('aria-expanded')).toBe('false');
  expect(screen.getAllByRole('table')).toEqual([attention]);
});

it.each([['organization_admin', true], ['environment_admin', false], ['operator', false]])('offers Run a container to %s: %s', async (role, want) => {
  const fetcher = stubHost(async () => json([{ id: 'a', name: 'Team', role }]), { ...endpoint, capabilities: ['container.configure', 'deployment.pull'] });
  await terminalOffered('a', fetcher);
  const link = screen.queryByRole('link', { name: 'Run a container' });
  expect(link !== null).toBe(want);
  if (link) expect(link.getAttribute('href')).toBe('/organizations/a/endpoints/ep_1/containers/new');
});

it.each([['missing deployment.pull', ['container.configure']], ['missing container.configure', ['deployment.pull']]])('hides Run a container when the agent is %s', async (_why, capabilities) => {
  const fetcher = stubHost(async () => json([{ id: 'a', name: 'Team', role: 'organization_admin' }]), { ...endpoint, capabilities });
  await terminalOffered('a', fetcher);
  expect(screen.queryByRole('link', { name: 'Run a container' })).toBeNull();
});

it('reports a cluster workload command on the status line above the tables', async () => {
  const now = new Date().toISOString();
  const cluster = { ...endpoint, runtime: 'kubernetes', capabilities: ['kubernetes.inventory', 'kubernetes.workloads'], deploy_namespaces: ['shop'] };
  const kubernetes = { nodes: [], namespaces: ['shop'], workloads: [{ kind: 'Deployment', namespace: 'shop', name: 'web', desired: 1, ready: 1, updated: 1, images: [], paused: false }], pods: [], services: [], claims: [] };
  const snapshot = { generation: 1, observed_at: now, engine: { runtime: 'kubernetes', version: '', api_version: '', os: '', arch: '', kernel: '', cpus: 0, memory_bytes: 0, hostname: '' }, containers: [], images: [], networks: [], volumes: [], kubernetes };
  const posted: string[] = [];
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    if (init?.method === 'POST') { posted.push(String(init.body)); return json({ id: 'k1', action: 'workload.restart', outcome: '' }, 202); }
    if (url.endsWith('/inventory')) return json({ endpoint_id: 'ep_1', state: 'active', generation: 1, observed_at: now, received_at: now, snapshot });
    if (url === '/api/organizations') return json([{ id: 'a', name: 'Team', role: 'operator' }]);
    if (url.endsWith('/samples') || url.includes('/commands') || url.endsWith('/applications')) return json([]);
    return json(cluster);
  }));
  const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true);
  render(<EndpointPage org="a" endpoint="ep_1" />);
  fireEvent.click(await screen.findByRole('button', { name: 'Restart shop/web' }));
  await waitFor(() => expect(screen.getAllByRole('status').some((s) => s.textContent === 'shop/web · Command sent; waiting for the cluster agent. Do not retry while its outcome is unknown.')).toBe(true));
  expect(posted).toEqual([JSON.stringify({ action: 'workload.restart', reference: 'shop/deployment/web' })]);
  confirm.mockRestore();
});

it('lists every cluster command, pod deletes included, under the cluster Activity tab in fixed words', async () => {
  const now = new Date().toISOString();
  const cluster = { ...endpoint, runtime: 'kubernetes', capabilities: ['kubernetes.inventory'] };
  const requests: string[] = [];
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    requests.push(url);
    if (url.includes('/commands')) return json([
      { id: 'k1', action: 'pod.delete', reference: 'shop/pod/web-1', outcome: 'succeeded', created_at: now },
      { id: 'k2', action: 'workload.scale', reference: 'shop/deployment/web', outcome: 'denied', detail: 'forbidden', created_at: now },
      { id: 'k3', action: 'workload.restart', reference: 'shop/deployment/web', outcome: '', created_at: now },
      { id: 'k4', action: '<b>odd</b>', reference: 'shop/deployment/web', outcome: 'exploded', detail: 'raw agent text', created_at: now },
    ]);
    if (url.endsWith('/inventory')) return json({}, 404);
    if (url.endsWith('/samples') || url.endsWith('/applications') || url === '/api/organizations') return json([]);
    return json(cluster);
  }));
  render(<EndpointPage org="a" endpoint="ep_1" />);
  fireEvent.click(await screen.findByRole('button', { name: 'Activity' }));
  const list = await screen.findByRole('list');
  expect(list.textContent).toContain('shop/pod/web-1 · Delete done.');
  expect(list.textContent).toContain("shop/deployment/web · Scale refused. The agent's role does not allow this.");
  expect(list.textContent).toContain('shop/deployment/web · Restart pending.');
  expect(list.textContent).toContain('shop/deployment/web · Command unrecognised outcome.');
  expect(list.textContent).not.toContain('odd');
  expect(list.textContent).not.toContain('raw agent text');
  expect(requests).toContain('/api/organizations/a/endpoints/ep_1/commands?limit=50');
});

const imageContainer = { id: 'a'.repeat(64), name: 'web', image: 'nginx:latest', image_id: 'sha256:' + 'b'.repeat(64), state: 'running', status: 'Up', created_at: '1970-01-01T00:00:07Z', ports: [], labels: {}, networks: [] };
const imageConfiguration = {
  ...EMPTY_SPEC, target: { container_id: imageContainer.id, image_id: imageContainer.image_id, created_unix: 7 }, observed_at: '2026-10-03T00:00:00Z',
  name: 'web', image_id: imageContainer.image_id, image: { reference: 'nginx:latest', digest: 'sha256:' + 'c'.repeat(64) },
  env: [{ name: 'TOKEN', value: 'private-value' }], labels: { CI_BUILD: 'x'.repeat(981) },
  command: ['nginx'], restart: 'always', ports: [{ host: 8080, container: 80, protocol: 'tcp' }],
  mounts: [{ kind: 'bind', source: '/srv/data', target: '/data', read_only: false }], network_mode: 'bridge',
  extra_hosts: ['internal:192.168.1.2'], dns: ['192.168.1.1'],
};
function imageRoutes(options: { configuration?: Response; losePost?: boolean } = {}) {
  let removed = false;
  const now = new Date().toISOString();
  const command = { id: 'image1', action: 'container.recreate', outcome: 'succeeded', result: { steps: [{ service: 'direct', step: 'pull', outcome: 'succeeded', detail: '' }], services: [{ service: 'direct', container_id: 'd'.repeat(64), image_id: 'new', created_unix: 8 }] } };
  const fetcher = vi.fn(async (input: RequestInfo | URL, _init?: RequestInit) => {
    const url = String(input);
    if (url.endsWith('/api/organizations')) return json([{ id: 'a', role: 'organization_admin' }]);
    if (url.endsWith('/configuration')) return options.configuration ?? json(imageConfiguration);
    if (url.endsWith('/updates/check')) return json({ image_id: imageContainer.image_id, verdict: 'update_available' });
    if (url.endsWith('/recreate')) { if (options.losePost) throw new Error('lost'); return json({ id: 'image1', action: 'container.recreate', outcome: '' }, 202); }
    if (url.endsWith('/commands/image1')) { removed = true; return json(command); }
    if (url.endsWith('/inventory')) return json({ endpoint_id: 'ep_1', generation: 1, observed_at: now, received_at: now, snapshot: { generation: 1, engine: {}, containers: removed ? [] : [imageContainer], images: [], networks: [], volumes: [] } });
    if (url.endsWith('/samples') || url.includes('/commands') || url.endsWith('/applications')) return json([]);
    return json({ ...endpoint, capabilities: ['container.configure', 'deployment.pull'] });
  });
  vi.stubGlobal('fetch', fetcher);
  return fetcher;
}
it('updates in one click, preserves settings, and keeps the result after filtering and replacement', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'setTimeout', 'clearTimeout'], shouldAdvanceTime: true });
  document.cookie = 'ky_csrf=one-click';
  const fetcher = imageRoutes();
  render(<EndpointPage org="a" endpoint="ep_1" />);
  fireEvent.click(await screen.findByRole('button', { name: 'Show details for web' }));
  const update = await screen.findByRole('button', { name: 'Update image' });
  await act(async () => { fireEvent.click(update); fireEvent.click(update); });
  const posts = fetcher.mock.calls.filter(([url]) => String(url).endsWith('/recreate'));
  expect(posts).toHaveLength(1);
  const post = posts[0];
  const body = JSON.parse(String(post?.[1]?.body));
  const { target: _target, observed_at: _observed, ...kept } = imageConfiguration;
  expect(body.spec).toEqual({ ...kept, image_id: '', image: { reference: 'nginx:latest', digest: '' } });
  expect(body.confirm).toBe('web');
  expect(body.expects).toEqual({ image_id: imageContainer.image_id, created_unix: 7, state: 'running' });
  expect(body.acknowledge_binds).toEqual([]);
  expect(new Headers(post?.[1]?.headers).get('X-CSRF-Token')).toBe('one-click');
  expect(document.body.innerHTML).not.toContain('private-value');
  fireEvent.change(screen.getByLabelText('Find containers'), { target: { value: 'missing' } });
  expect(screen.queryByRole('button', { name: 'Update image' })).toBeNull();
  expect(screen.getByRole('region', { name: 'Last image update' }).textContent).toContain('waiting for the host');
  fireEvent.click(screen.getByRole('button', { name: 'Images' }));
  await act(async () => { await vi.advanceTimersByTimeAsync(1500); });
  expect(screen.getByRole('region', { name: 'Last image update' }).textContent).toContain('Done.');
  expect(screen.getByRole('link', { name: 'Open the new container' }).getAttribute('href')).toContain('d'.repeat(64));
  expect(posts).toHaveLength(1);
});
it('locks a lost update response across row unmounts instead of resubmitting', async () => {
  const fetcher = imageRoutes({ losePost: true });
  render(<EndpointPage org="a" endpoint="ep_1" />);
  fireEvent.click(await screen.findByRole('button', { name: 'Show details for web' }));
  const update = await screen.findByRole('button', { name: 'Update image' });
  await act(async () => { fireEvent.click(update); });
  expect(screen.getByRole('alert').textContent).toContain('may have been sent');
  fireEvent.change(screen.getByLabelText('Find containers'), { target: { value: 'missing' } });
  fireEvent.change(screen.getByLabelText('Find containers'), { target: { value: '' } });
  fireEvent.click(screen.getByRole('button', { name: 'Show details for web' }));
  const button = screen.getByRole('button', { name: 'Update image' });
  expect((button as HTMLButtonElement).disabled).toBe(true);
  fireEvent.click(button);
  expect(fetcher.mock.calls.filter(([url]) => String(url).endsWith('/recreate'))).toHaveLength(1);
});
it.each([
  [json({ code: 'application_managed', error: 'private server diagnostic' }, 409), 'An application manages'],
  [json({ ...imageConfiguration, unsupported: ['labels_truncated'] }), 'Cannot update without losing settings'],
  [json({ ...imageConfiguration, target: { ...imageConfiguration.target, image_id: 'wrong' } }), 'did not match this container'],
])('refuses an unavailable or incomplete configuration without sending an update', async (configuration, text) => {
  const fetcher = imageRoutes({ configuration });
  render(<EndpointPage org="a" endpoint="ep_1" />);
  fireEvent.click(await screen.findByRole('button', { name: 'Show details for web' }));
  const update = await screen.findByRole('button', { name: 'Update image' });
  await act(async () => { fireEvent.click(update); });
  expect(screen.getByRole('alert').textContent).toContain(text);
  expect(document.body.textContent).not.toContain('private server diagnostic');
  expect(fetcher.mock.calls.some(([url]) => String(url).endsWith('/recreate'))).toBe(false);
});

it('offers one-click Update image on an unmanaged cluster Deployment and none on a managed one', async () => {
  const now = new Date().toISOString();
  const cluster = { ...endpoint, runtime: 'kubernetes', capabilities: ['kubernetes.inventory', 'kubernetes.workloads'], deploy_namespaces: ['shop'] };
  const workload = (name: string, application?: string) => ({ kind: 'Deployment', namespace: 'shop', name, desired: 1, ready: 1, updated: 1, images: ['ghcr.io/acme/web:2'], paused: false, application });
  const kubernetes = { nodes: [], namespaces: ['shop'], workloads: [workload('web'), workload('managed', 'app-1')], pods: [], services: [], claims: [] };
  const snapshot = { generation: 1, observed_at: now, engine: { runtime: 'kubernetes', version: '', api_version: '', os: '', arch: '', kernel: '', cpus: 0, memory_bytes: 0, hostname: '' }, containers: [], images: [], networks: [], volumes: [], kubernetes };
  const container = { name: 'web', image: 'ghcr.io/acme/web:2', image_id: '', command: [], args: [], env: [], resources: { cpu_request: '', cpu_limit: '', memory_request: '', memory_limit: '' } };
  const configuration = { target: { namespace: 'shop', kind: 'deployment', name: 'web' }, observed_at: now, resource_version: '42', replicas: 1, paused: false, strategy: 'RollingUpdate', containers: [container], init_containers: [], env_from: [], managed: false, unsupported: [] };
  const calls: [string, RequestInit | undefined][] = [];
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    calls.push([url, init]);
    if (url.endsWith('/web/updates/check')) return json({ workload: 'shop/deployment/web', verdict: 'update_available' });
    if (url.endsWith('/updates/check')) return json({ workload: 'shop/deployment/managed', verdict: 'managed' });
    if (url.endsWith('/configuration')) return json(configuration);
    if (url.endsWith('/apply')) return json({ id: 'w1', action: 'workload.apply', outcome: '' }, 202);
    if (url.endsWith('/inventory')) return json({ endpoint_id: 'ep_1', state: 'active', generation: 1, observed_at: now, received_at: now, snapshot });
    if (url === '/api/organizations') return json([{ id: 'a', name: 'Team', role: 'organization_admin' }]);
    if (url.endsWith('/samples') || url.includes('/commands') || url.endsWith('/applications')) return json([]);
    return json(cluster);
  }));
  render(<EndpointPage org="a" endpoint="ep_1" />);
  const buttons = await screen.findAllByRole('button', { name: 'Update image' });
  expect(buttons).toHaveLength(1);
  expect(screen.getByRole('button', { name: 'Check image update for shop/web' })).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Check image update for shop/managed' })).toBeNull();
  await waitFor(() => expect((buttons[0] as HTMLButtonElement).disabled).toBe(false)); // offered once the check answers
  await act(async () => { fireEvent.click(buttons[0]!); });
  const apply = calls.find(([url]) => url.endsWith('/apply'));
  const urls = calls.map(([url]) => url);
  expect(urls.findIndex((u) => u.endsWith('/web/configuration'))).toBeGreaterThan(-1);
  expect(urls.findIndex((u) => u.endsWith('/web/configuration'))).toBeLessThan(urls.findIndex((u) => u.endsWith('/apply')));
  expect(apply?.[0]).toContain('/workloads/shop/deployment/web/apply');
  expect(JSON.parse(String(apply?.[1]?.body)).pull).toEqual(['web']);
});

it('auto-checks only workloads in granted namespaces; others check on demand', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'], shouldAdvanceTime: true });
  const now = new Date().toISOString();
  const cluster = { ...endpoint, runtime: 'kubernetes', capabilities: ['kubernetes.inventory', 'kubernetes.workloads'], deploy_namespaces: ['shop'] };
  const workload = (namespace: string, name: string) => ({ kind: 'Deployment', namespace, name, desired: 1, ready: 1, updated: 1, images: ['registry.k8s.io/x:1'], paused: false });
  const kubernetes = { nodes: [], namespaces: ['kube-system', 'shop'], workloads: [workload('shop', 'web'), workload('kube-system', 'coredns')], pods: [], services: [], claims: [] };
  const snapshot = { generation: 1, observed_at: now, engine: { runtime: 'kubernetes', version: '', api_version: '', os: '', arch: '', kernel: '', cpus: 0, memory_bytes: 0, hostname: '' }, containers: [], images: [], networks: [], volumes: [], kubernetes };
  const urls: string[] = [];
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    urls.push(url);
    if (url.endsWith('/web/updates/check')) return json({ workload: 'shop/deployment/web', verdict: 'up_to_date' });
    if (url.endsWith('/coredns/updates/check')) return json({ code: 'registry_not_configured' }, 409);
    if (url.endsWith('/inventory')) return json({ endpoint_id: 'ep_1', state: 'active', generation: 1, observed_at: now, received_at: now, snapshot });
    if (url === '/api/organizations') return json([{ id: 'a', name: 'Team', role: 'organization_admin' }]);
    if (url.endsWith('/samples') || url.includes('/commands') || url.endsWith('/applications')) return json([]);
    return json(cluster);
  }));
  render(<EndpointPage org="a" endpoint="ep_1" />);
  await screen.findByText('Up to date');
  expect(urls.filter((u) => u.endsWith('/updates/check'))).toEqual(['/api/organizations/a/endpoints/ep_1/workloads/shop/deployment/web/updates/check']);
  expect(screen.getByText('Not checked')).toBeTruthy();
  expect(screen.queryByText('Registry access not configured')).toBeNull();
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Check image update for kube-system/coredns' })); });
  await act(async () => { await vi.advanceTimersByTimeAsync(5100); });
  expect(await screen.findByText('Registry access not configured')).toBeTruthy();
  expect(urls.filter((u) => u.endsWith('/coredns/updates/check'))).toHaveLength(1);
});

function clusterRoutes(role: string, capabilities: string[], settled: { done: boolean } = { done: false }, read: Promise<void> = Promise.resolve()) {
  const now = new Date().toISOString();
  const cluster = { ...endpoint, runtime: 'kubernetes', capabilities, deploy_namespaces: ['shop'] };
  const kubernetes = { nodes: [], namespaces: ['shop'], workloads: [{ kind: 'Deployment', namespace: 'shop', name: 'web', desired: 1, ready: 1, updated: 1, images: ['ghcr.io/acme/web:2'], paused: false }], pods: [], services: [], claims: [] };
  const snapshot = { generation: 1, observed_at: now, engine: { runtime: 'kubernetes', version: '', api_version: '', os: '', arch: '', kernel: '', cpus: 0, memory_bytes: 0, hostname: '' }, containers: [], images: [], networks: [], volumes: [], kubernetes };
  const container = { name: 'web', image: 'ghcr.io/acme/web:2', image_id: '', command: [], args: [], env: [], resources: { cpu_request: '', cpu_limit: '', memory_request: '', memory_limit: '' } };
  const configuration = { target: { namespace: 'shop', kind: 'deployment', name: 'web' }, observed_at: now, resource_version: '42', replicas: 1, paused: false, strategy: 'RollingUpdate', containers: [container], init_containers: [], env_from: [], managed: false, unsupported: [] };
  const urls: string[] = [];
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    urls.push(url);
    if (url.endsWith('/updates/check')) return json({ workload: 'shop/deployment/web', verdict: 'update_available' });
    if (url.endsWith('/configuration')) { await read; return json(configuration); }
    if (url.endsWith('/apply')) return json({ id: 'w1', action: 'workload.apply', outcome: '' }, 202);
    if (url.endsWith('/commands/w1')) return json({ id: 'w1', action: 'workload.apply', outcome: settled.done ? 'succeeded' : '' });
    if (url.endsWith('/inventory')) return json({ endpoint_id: 'ep_1', state: 'active', generation: 1, observed_at: now, received_at: now, snapshot });
    if (url === '/api/organizations') return json([{ id: 'a', name: 'Team', role }]);
    if (url.endsWith('/samples') || url.includes('/commands') || url.endsWith('/applications')) return json([]);
    return json(cluster);
  }));
  return urls;
}
it('explains a pending workload update in its row, locks every Update button and reports the settled command there', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'setTimeout', 'clearTimeout'], shouldAdvanceTime: true });
  const settled = { done: false };
  let release = () => {};
  clusterRoutes('organization_admin', ['kubernetes.inventory', 'kubernetes.workloads'], settled, new Promise<void>((resolve) => { release = resolve; }));
  render(<EndpointPage org="a" endpoint="ep_1" />);
  const update = await screen.findByRole('button', { name: 'Update image' });
  await waitFor(() => expect((update as HTMLButtonElement).disabled).toBe(false));
  // #143: progress and outcome sit in the row that started them, as a word-and-dot status.
  const row = update.closest('tr') as HTMLElement;
  const line = () => within(row).getAllByRole('status').find((s) => s.classList.contains('ky-row-status'));
  await act(async () => { fireEvent.click(update); });
  expect(line()?.textContent).toBe('In progress Reading current settings and submitting the workload image update…');
  expect(line()?.querySelector('.ky-status')?.getAttribute('data-ky-status')).toBe('warning');
  await act(async () => { release(); });
  await waitFor(() => expect(line()?.textContent).toBe('In progress Updating shop/web; waiting for the cluster agent. Do not retry while its outcome is unknown.'));
  for (const b of screen.getAllByRole('button', { name: 'Update image' })) expect((b as HTMLButtonElement).disabled).toBe(true);
  settled.done = true;
  await act(async () => { await vi.advanceTimersByTimeAsync(1500); });
  expect(line()?.textContent).toBe('Updated shop/web · Apply done.');
  expect(line()?.querySelector('.ky-status')?.getAttribute('data-ky-status')).toBe('success');
  expect(screen.getAllByRole('status').filter((s) => s.textContent?.includes('shop/web'))).toEqual([line()]);
});
it.each([['viewer', ['kubernetes.inventory', 'kubernetes.workloads']], ['organization_admin', ['kubernetes.inventory']]])('shows no Update column and checks nothing for %s with %j', async (role, capabilities) => {
  const urls = clusterRoutes(role, capabilities);
  render(<EndpointPage org="a" endpoint="ep_1" />);
  await screen.findByText('shop/web');
  await act(async () => {});
  expect(screen.queryByRole('columnheader', { name: 'Update' })).toBeNull();
  expect(screen.queryByRole('button', { name: 'Update image' })).toBeNull();
  expect(urls.some((u) => u.endsWith('/updates/check'))).toBe(false);
});
