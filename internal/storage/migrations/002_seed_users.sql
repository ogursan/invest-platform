INSERT INTO users (id, name, role) VALUES
    ('region-1', 'Томская область', 'region'),
    ('region-2', 'Новосибирская область', 'region'),
    ('technologist-1', 'Технологическая компания 1', 'technologist'),
    ('technologist-2', 'Технологическая компания 2', 'technologist'),
    ('expert-1', 'Эксперт', 'expert'),
    ('investor-1', 'Инвестор 1', 'investor'),
    ('investor-2', 'Инвестор 2', 'investor')
ON CONFLICT (id) DO NOTHING;
