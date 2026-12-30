create table projects (
  id integer primary key not null,
  name varchar(255) not null
);

-- Start without a constraint so the plan adds it on every MySQL version.
create table issues (
  id integer primary key not null,
  project_id integer
);
