package postgres

// ccSwitchRoutesToPathRoutesSQL keeps the addresses of CC Switch import presets
// working after the presets themselves were removed.
//
// Every preset had a request path of its own ("/<group>/cs_<token>") that the
// request path resolver looked up in ccswitch_import_configs. Clients imported
// through a preset have that path in their configuration, so dropping the lookup
// alone would answer all of them with route_group_unavailable. A preset path
// always meant "send this to the preset's channel group", which is what a path
// route is, so each one becomes a path route of its tenant.
//
// What is left behind on purpose:
//
//   - model renames. A preset could map the model a client asks for to another
//     one; a path route cannot, and a client that relied on it now has to name a
//     model its channel group serves (or the tenant defines a virtual model).
//   - presets whose channel group the tenant no longer has. They could not serve
//     a request anyway, and saving routing rejects a path route to an unknown
//     group, so carrying them over would block every later edit in the panel.
//   - ccswitch_import_configs itself. Nothing reads it any more; keeping the rows
//     lets the previous build start again on the same database.
//
// The version is bumped so that a routing form opened before the upgrade is
// refused as stale instead of saving over the added routes.
const ccSwitchRoutesToPathRoutesSQL = `
WITH stored AS (
  SELECT tenant_id, id,
         CASE WHEN btrim(payload) = '' THEN '{}'::jsonb ELSE payload::jsonb END AS payload
    FROM routing_config
   WHERE id = 1
     FOR UPDATE
), presets AS (
  SELECT tenant_id, route_path,
         lower(btrim((CASE WHEN btrim(allowed_channel_groups) = '' THEN '[]'::jsonb
                           ELSE allowed_channel_groups::jsonb END) ->> 0)) AS channel_group
    FROM ccswitch_import_configs
   WHERE route_path <> ''
), added AS (
  SELECT stored.tenant_id,
         jsonb_agg(jsonb_build_object(
           'path', presets.route_path,
           'group', presets.channel_group,
           'strip-prefix', true,
           'fallback', 'none'
         ) ORDER BY presets.route_path) AS routes
    FROM stored
    JOIN presets ON presets.tenant_id = stored.tenant_id
   WHERE jsonb_path_exists(stored.payload, '$."channel-groups"[*] ? (@.name == $name)',
                           jsonb_build_object('name', presets.channel_group))
     AND NOT jsonb_path_exists(stored.payload, '$."path-routes"[*] ? (@.path == $path)',
                               jsonb_build_object('path', presets.route_path))
   GROUP BY stored.tenant_id
)
UPDATE routing_config
   SET payload = jsonb_set(
         stored.payload, '{path-routes}',
         CASE WHEN jsonb_typeof(stored.payload -> 'path-routes') = 'array'
              THEN stored.payload -> 'path-routes' ELSE '[]'::jsonb END || added.routes
       )::text,
       version = routing_config.version + 1,
       updated_at = to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
  FROM stored
  JOIN added ON added.tenant_id = stored.tenant_id
 WHERE routing_config.tenant_id = stored.tenant_id
   AND routing_config.id = stored.id;
`
