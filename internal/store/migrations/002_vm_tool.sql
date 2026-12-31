-- +goose Up

-- Which tool made the boxes, as named by POUCH_VM. Always one row. Before
-- this table, real boxes could only come from msb.
CREATE TABLE vm_tool (
    name TEXT NOT NULL
);
INSERT INTO vm_tool (name) VALUES ('msb');
