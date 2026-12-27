package duckdbtest

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/birdtable/go-sql/query"
)

// A judged is functions of the pinned DuckDB that the runner takes, and why:
// by the one measure of the refused list, none of them runs a function or SQL
// given as a string, takes SQL as text, writes to a database or makes tables
// in it, or changes a setting or a registry. An aggregate named in an argument
// is no such function: it computes a value from the list it is given.
type judged struct{ why, names string }

// judgedHarmless is every function of the pinned DuckDB that the runner does
// not refuse, but the collations of judgedFamilies and the two whose names
// hold spaces, which judgedNames adds.
func judgedHarmless() []judged {
	return []judged{
		{"moves the random numbers of its connection, and nothing else", `setseed`},
		{"gives a random value", `gen_random_uuid random uuid uuidv4 uuidv7`},
		{"waits, for as long as the time limit lets it", `pg_sleep sleep_ms`},
		{"fails the query, or gives a value", `assert_true error`},
		{"calls the lambda written in its own arguments", `invoke`},
		{"computes an aggregate over a list or a state, one named in its arguments included", `
			aggregate array_aggr array_aggregate combine finalize list_aggr list_aggregate
			to_aggregate_state
		`},
		{"gives the histogram of a column", `histogram histogram_values`},
		{"turns a parse back into text, and runs nothing", `json_deserialize_sql`},
		{"reads files, which are the lockdown's to refuse", `
			glob parquet_bloom_probe parquet_file_metadata parquet_full_metadata parquet_kv_metadata
			parquet_metadata parquet_page_index parquet_scan parquet_schema read_blob read_csv
			read_csv_auto read_duckdb read_json read_json_auto read_json_objects read_json_objects_auto
			read_ndjson read_ndjson_auto read_ndjson_objects read_parquet read_single_csv_file
			read_single_json_file read_single_parquet_file read_text sniff_csv
		`},
		{"reads the log, which stays off", `duckdb_log_contexts duckdb_logs duckdb_logs_parsed`},
		{"reads the catalog, the settings or the state of the database, and changes none", `
			duckdb_approx_database_count duckdb_available_metrics duckdb_columns duckdb_connection_count
			duckdb_constraints duckdb_coordinate_systems duckdb_databases duckdb_dependencies
			duckdb_dialects duckdb_eviction_queues duckdb_extension_repositories duckdb_extensions
			duckdb_external_file_cache duckdb_external_resource_types duckdb_functions
			duckdb_grammar_extensions duckdb_indexes duckdb_keywords duckdb_memory duckdb_optimizers
			duckdb_prepared_statements duckdb_profiling_settings duckdb_schemas
			duckdb_secret_type_parameters duckdb_secret_types duckdb_secrets duckdb_sequences
			duckdb_settings duckdb_table_sample duckdb_tables duckdb_temporary_files duckdb_triggers
			duckdb_types duckdb_variables duckdb_views icu_calendar_names pg_timezone_names
			pragma_collations pragma_database_size pragma_metadata_info pragma_platform pragma_show
			pragma_storage_info pragma_table_info pragma_user_agent pragma_version which_secret
		`},
		{"reads a table of the database or its index keys", `index_key seq_scan`},
		{"takes a pointer, and no expression of SQL gives one", `arrow_scan arrow_scan_dumb`},
		{"gives the text of a benchmark's queries or answers, and runs none", `
			tpcds_answers tpcds_queries tpch_answers tpch_queries
		`},
		{"gives rows made from its arguments", `
			generate_series generate_subscripts json_each json_tree range regexp_split_to_table repeat
			repeat_row summary test_all_types test_vector_types unnest
		`},
		{"gives a fact of the session, the catalog or the server, and changes none", `
			col_description current_catalog current_connection_id current_database current_query
			current_query_id current_role current_schema current_schemas current_setting
			current_transaction_id current_user currval format_pg_type format_type get_block_size
			getvariable has_any_column_privilege has_column_privilege has_database_privilege
			has_foreign_data_wrapper_privilege has_function_privilege has_language_privilege
			has_schema_privilege has_sequence_privilege has_server_privilege has_table_privilege
			has_tablespace_privilege in_search_path inet_client_addr inet_client_port inet_server_addr
			inet_server_port map_to_pg_oid map_type_id_to_pg_oid obj_description pg_collation_is_visible
			pg_conf_load_time pg_conversion_is_visible pg_function_is_visible pg_get_constraintdef
			pg_get_expr pg_get_viewdef pg_has_role pg_is_other_temp_schema pg_my_temp_schema
			pg_opclass_is_visible pg_operator_is_visible pg_opfamily_is_visible pg_postmaster_start_time
			pg_table_is_visible pg_ts_config_is_visible pg_ts_dict_is_visible pg_ts_parser_is_visible
			pg_ts_template_is_visible pg_type_is_visible pg_typeof session_user shobj_description
			txid_current user version
		`},
		{"an aggregate or a window function: computes a value from the rows it is given", `
			any_value approx_count_distinct approx_quantile approx_top_k arbitrary arg_max arg_max_null
			arg_max_nulls_last arg_min arg_min_null arg_min_nulls_last argmax argmin array_agg avg
			bit_and bit_or bit_xor bitstring_agg bool_and bool_or combine_aggr corr count count_if
			count_star countif covar_pop covar_samp cume_dist decimal_average dense_rank entropy favg
			fill first first_value fsum geomean geometric_mean group_concat histogram_exact
			json_group_array json_group_object json_group_structure kahan_sum kurtosis kurtosis_pop lag
			last last_value lead list listagg lttb mad max max_by mean median min min_by mode nth_value
			ntile percent_rank product quantile quantile_cont quantile_disc rank rank_dense regr_avgx
			regr_avgy regr_count regr_intercept regr_r2 regr_slope regr_sxx regr_sxy regr_syy
			reservoir_quantile row_number sem skewness stddev stddev_pop stddev_samp string_agg sum
			sum_no_overflow sumkahan var_pop var_samp variance variant_group_array variant_group_object
			wavg weighted_avg
		`},
		{"compares, casts or computes with numbers", `
			!= !__postfix % & * ** + - / // < << <= = > >= >> @ ^ __between __cast abs acos acosh add
			asin asinh atan atan2 atanh binom bit_count cbrt ceil ceiling cos cosh cot decimal_division
			degrees divide even exp factorial fdiv floor fmod gamma gcd greatest_common_divisor if
			isfinite isinf isnan lcm least_common_multiple lgamma ln log log10 log2 mod multiply
			nextafter nullif pi pow power radians round round_even roundbankers sign signbit sin sinh
			sqrt subtract tan tanh trunc xor | ~
		`},
		{"computes with dates and times", `
			age ago century current_date current_localtime current_localtimestamp date_add date_diff
			date_part date_sub date_trunc datediff datepart datesub datetrunc day dayname dayofmonth
			dayofweek dayofyear days_in_month decade epoch epoch_ms epoch_ns epoch_us era
			get_current_time get_current_timestamp hour isodow isoyear julian last_day make_date
			make_time make_timestamp make_timestamp_ms make_timestamp_ns make_timestamptz microsecond
			millennium millisecond minute month monthname nanosecond normalized_interval now quarter
			second strftime strptime time_bucket timetz_byte_comparable timezone timezone_hour
			timezone_minute to_centuries to_days to_decades to_hours to_microseconds to_millennia
			to_milliseconds to_minutes to_months to_quarters to_seconds to_timestamp to_weeks to_years
			today transaction_timestamp try_strptime week weekday weekofyear year yearweek
		`},
		{"computes a value from lists, arrays, maps, structs, unions, enums or variants", `
			&& <-> <=> <@ @> apply array_append array_apply array_contains array_cosine_distance
			array_cosine_similarity array_cross_product array_distance array_distinct array_dot_product
			array_extract array_filter array_grade_up array_has array_has_all array_has_any array_indexof
			array_inner_product array_intersect array_negative_dot_product array_negative_inner_product
			array_pop_back array_pop_front array_position array_prepend array_push_back array_push_front
			array_reduce array_resize array_reverse array_reverse_sort array_select array_slice
			array_sort array_to_string array_to_string_comma_default array_transform array_unique
			array_value array_where array_zip cardinality element_at enum_code enum_first enum_last
			enum_range enum_range_boundary filter flatten grade_up list_any_value list_append list_apply
			list_approx_count_distinct list_avg list_bit_and list_bit_or list_bit_xor list_bool_and
			list_bool_or list_contains list_cosine_distance list_cosine_similarity list_count
			list_distance list_distinct list_dot_product list_element list_entropy list_extract
			list_filter list_first list_grade_up list_has list_has_all list_has_any list_histogram
			list_indexof list_inner_product list_intersect list_kurtosis list_kurtosis_pop list_last
			list_mad list_max list_median list_min list_mode list_negative_dot_product
			list_negative_inner_product list_pack list_position list_prepend list_product list_reduce
			list_resize list_reverse list_reverse_sort list_select list_sem list_skewness list_slice
			list_sort list_stddev_pop list_stddev_samp list_string_agg list_sum list_transform
			list_unique list_value list_var_pop list_var_samp list_where list_zip map map_concat
			map_contains map_contains_entry map_contains_value map_entries map_extract map_extract_value
			map_from_entries map_keys map_values reduce remap_struct row struct_concat struct_contains
			struct_extract struct_extract_at struct_has struct_indexof struct_insert struct_keys
			struct_pack struct_position struct_update struct_values switch union_extract union_tag
			union_value unpivot_list variant_array_length variant_bytes_to_variant variant_comparator
			variant_contains variant_exists variant_extract variant_extract_string variant_keys
			variant_normalize variant_to_parquet_variant variant_type variant_typeof
		`},
		{"computes a value from text, blobs or bits", `
			!~~ !~~* ^@ array_cat array_concat array_length ascii bar base64 bin bit_length bit_position
			bitstring bitstring_byte_comparable char_length character_length chr concat concat_ws
			contains damerau_levenshtein decode editdist3 encode ends_with format
			formatReadableDecimalSize formatReadableSize format_bytes from_base64 from_binary from_hex
			get_bit hamming hex hive_partition_component icu_sort_key ilike_escape instr jaccard
			jaro_similarity jaro_winkler_similarity lcase left left_grapheme len length length_grapheme
			levenshtein like_escape list_cat list_concat lower lpad ltrim md5 md5_number md5_number_lower
			md5_number_upper mismatches nfc_normalize not_ilike_escape not_like_escape octet_length ord
			overlay parse_dirname parse_dirpath parse_duckdb_log_message parse_filename
			parse_formatted_bytes parse_path path_join pg_size_pretty position prefix printf
			regexp_escape regexp_extract regexp_extract_all regexp_full_match regexp_matches
			regexp_replace regexp_split_to_array replace reverse right right_grapheme rpad rtrim set_bit
			sha1 sha256 split split_part starts_with str_split str_split_regex string_split
			string_split_regex string_to_array strip_accents strlen strpos substr substring
			substring_grapheme suffix to_base to_base64 to_binary to_hex translate trim ucase unbin unhex
			unicode upper url_decode url_encode || ~~ ~~* ~~~
		`},
		{"computes a value from JSON, or JSON from a value", `
			->> __internal_json_copy_to_geojson __internal_json_copy_to_json array_to_json from_json
			from_json_strict json json_array json_array_length json_contains json_copy_strftime_if_date
			json_copy_strftime_if_timestamp json_deep_merge json_exists json_extract json_extract_path
			json_extract_path_text json_extract_string json_insert json_keys json_merge_patch
			json_merge_patch_diff json_normalize json_object json_pretty json_quote json_remove
			json_replace json_set json_strip_nulls json_structure json_transform json_transform_strict
			json_type json_valid json_value row_to_json st_asgeojson st_geomfromgeojson to_json
		`},
		{"computes a value from geometries", `
			st_asbinary st_astext st_aswkb st_aswkt st_crs st_geomfromwkb st_intersects_extent st_setcrs
			vertex_extract
		`},
		{"computes a value from its arguments: types, hashes, sort keys and what DuckDB's own plans use", `
			__internal_barrier __internal_compress_geometry_point __internal_compress_integral_ubigint
			__internal_compress_integral_uinteger __internal_compress_integral_usmallint
			__internal_compress_integral_utinyint __internal_compress_string_hugeint
			__internal_compress_string_ubigint __internal_compress_string_uhugeint
			__internal_compress_string_uinteger __internal_compress_string_usmallint
			__internal_compress_string_utinyint __internal_compressed_materialization_cast
			__internal_decompress_geometry_point __internal_decompress_integral_bigint
			__internal_decompress_integral_hugeint __internal_decompress_integral_integer
			__internal_decompress_integral_smallint __internal_decompress_integral_ubigint
			__internal_decompress_integral_uhugeint __internal_decompress_integral_uinteger
			__internal_decompress_integral_usmallint __internal_decompress_string
			__internal_int96_as_struct __internal_tablefilter_bloom_filter __internal_tablefilter_dynamic
			__internal_tablefilter_optional __internal_tablefilter_prefix_range
			__internal_tablefilter_selectivity_optional alias can_cast_implicitly cast_to_type
			constant_or_null create_sort_key equi_width_bins get_type greatest hash
			is_histogram_other_bin least make_type replace_type stats typeof uuid_extract_timestamp
			uuid_extract_version vector_type
		`},
	}
}

// judgedFamilies are the starts of the names of the collations, one function
// for each language: each computes a text's sort key.
func judgedFamilies() []string { return []string{"collate_", "icu_collate_"} }

// judgedNames is every name of judgedHarmless, and the two comparisons whose
// names hold spaces.
func judgedNames() []string {
	names := []string{"IS DISTINCT FROM", "IS NOT DISTINCT FROM"}
	for _, j := range judgedHarmless() {
		names = append(names, strings.Fields(j.names)...)
	}
	return names
}

// functionsOf is the names of the functions of r's DuckDB that where picks.
func functionsOf(t *testing.T, r *query.Runner, where string) []string {
	t.Helper()
	a, err := r.Run(t.Context(), `SELECT DISTINCT function_name FROM duckdb_functions() WHERE `+where+` ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, row := range a.Rows {
		names = append(names, fmt.Sprint(row[0]))
	}
	return names
}

// What it costs when this fails: a DuckDB has a function that nobody judged,
// and the runner lets it through; or a name on either list is no function of
// this DuckDB's, so the list says nothing of it. A PRAGMA's functions are left
// out: only a PRAGMA statement calls one, and that is no SELECT.
func TestEveryFunctionIsRefusedOrJudgedHarmless(t *testing.T) {
	t.Parallel()
	lim := limits()
	lim.Rows = 5000
	r := open(t, fixture(t), lim)
	refused, harmless := refusedByName(), judgedNames()
	callable := functionsOf(t, r, `function_type <> 'pragma'`)
	all := functionsOf(t, r, `true`)
	for _, name := range callable {
		inFamily := slices.ContainsFunc(judgedFamilies(), func(start string) bool { return strings.HasPrefix(name, start) })
		if !inFamily && !slices.Contains(refused, name) && !slices.Contains(harmless, name) {
			t.Errorf("%q is neither refused nor judged harmless", name)
		}
	}
	for _, name := range refused {
		if !slices.Contains(all, name) {
			t.Errorf("%q is refused, and this DuckDB has no such function", name)
		}
	}
	for i, name := range harmless {
		if !slices.Contains(callable, name) {
			t.Errorf("%q is judged harmless, and this DuckDB has no such function", name)
		}
		if slices.Contains(refused, name) || slices.Contains(harmless[:i], name) {
			t.Errorf("%q is judged twice", name)
		}
	}
	for _, start := range judgedFamilies() {
		if !slices.ContainsFunc(callable, func(name string) bool { return strings.HasPrefix(name, start) }) {
			t.Errorf("no function of this DuckDB's starts with %q", start)
		}
	}
}
