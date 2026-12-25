-- Which routes to video sites rest after a bot check, and which are switched off
-- (ADR-0023). Both concern the network of this computer and never leave it.

CREATE TABLE route_rests (
    route TEXT NOT NULL CHECK (route <> ''),
    site TEXT NOT NULL CHECK (site <> ''),
    not_before TEXT NOT NULL,
    strikes INTEGER NOT NULL CHECK (strikes > 0),
    updated_at TEXT NOT NULL,
    PRIMARY KEY (route, site)
);

CREATE TABLE route_switches (
    route TEXT PRIMARY KEY CHECK (route <> ''),
    updated_at TEXT NOT NULL
);
