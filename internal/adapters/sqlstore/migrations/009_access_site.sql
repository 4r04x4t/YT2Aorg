UPDATE proxies
SET site = CASE
    WHEN lower(site) IN ('youtube.com', 'www.youtube.com', 'youtu.be', 'www.youtu.be',
        'm.youtube.com', 'www.m.youtube.com', 'music.youtube.com', 'www.music.youtube.com')
        THEN 'youtube.com'
    WHEN substr(lower(site), 1, 4) = 'www.' AND length(site) > 4 THEN substr(lower(site), 5)
    ELSE lower(site)
END
WHERE site <> '';

UPDATE cookie_sessions
SET site = CASE
    WHEN lower(site) IN ('youtube.com', 'www.youtube.com', 'youtu.be', 'www.youtu.be',
        'm.youtube.com', 'www.m.youtube.com', 'music.youtube.com', 'www.music.youtube.com')
        THEN 'youtube.com'
    WHEN substr(lower(site), 1, 4) = 'www.' AND length(site) > 4 THEN substr(lower(site), 5)
    ELSE lower(site)
END;
