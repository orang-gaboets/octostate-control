# frozen_string_literal: true

require "base64"
require "digest"
require "minitest/autorun"
require "tmpdir"
require "fileutils"
require_relative "bootstrap_organization"

class BootstrapOrganizationTest < Minitest::Test
  BO = BootstrapOrganization
  MAIN_SHA = "a" * 40
  MAIN_TREE_SHA = "f" * 40
  HEAD_SHA = "b" * 40
  BLOB_SHA = "c" * 40
  TREE_SHA = "d" * 40
  COMMIT_SHA = "e" * 40
  BRANCH = "bootstrap/organization-baseline"
  FILE = "config/organization.yaml"

  YAML_BYTES = <<~YAML.freeze
    organization: orang-gaboets
    members:
      - username: maintainer-one
        role: member
    repositories:
      - owner: orang-gaboets
        name: public-project
        visibility: public
    teams:
      - slug: octostate-control-maintainers
        name: Octostate Control Maintainers
        privacy: closed
        members:
          - username: maintainer-one
            role: maintainer
  YAML
  DIGEST = Digest::SHA256.hexdigest(YAML_BYTES).freeze

  class FakeAPI
    Response = Struct.new(:status, :body)

    attr_reader :calls

    def initialize
      @calls = []
      @responses = {}
      @sequence = Hash.new { |hash, key| hash[key] = [] }
    end

    def stub(method, path, status: 200, body: {})
      @responses[[method, path]] = Response.new(status, body)
    end

    def sequence(method, path, *responses)
      @sequence[[method, path]] = responses.map do |response|
        response.is_a?(Response) ? response : Response.new(response.fetch(:status, 200), response.fetch(:body, {}))
      end
    end

    def request(method, path, body = nil)
      @calls << [method, path, body]
      key = [method, path]
      return @sequence[key].shift unless @sequence[key].empty?

      @responses.fetch(key) { Response.new(404, {}) }
    end
  end

  def membership_api(*states)
    api = FakeAPI.new
    logins = %w[original rerunner]
    logins.zip(states).each do |login, state|
      api.stub("GET", "/orgs/orang-gaboets/teams/octostate-control-maintainers/memberships/#{login}",
               status: state == :missing ? 404 : 200,
               body: state == :missing ? {} : { "state" => state.to_s })
    end
    api
  end

  def seed_empty_preflight(api)
    api.stub("GET", "/repos/orang-gaboets/octostate-control/git/ref/heads/main",
             body: { "object" => { "sha" => MAIN_SHA } })
    api.stub("GET", "/repos/orang-gaboets/octostate-control/contents/config/organization.yaml?ref=main", status: 404)
    api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls?state=all&per_page=100&page=1", body: [])
    api.stub("GET", "/repos/orang-gaboets/octostate-control/git/ref/heads/#{BRANCH}", status: 404)
  end

  def seed_exact_open_preflight(api, current_main_sha: MAIN_SHA, branch_sha: HEAD_SHA, file_mode: "100644")
    seed_empty_preflight(api)
    pulls_path = "/repos/orang-gaboets/octostate-control/pulls?state=all&per_page=100&page=1"
    api.stub("GET", pulls_path, body: [{
      "number" => 12,
      "state" => "open",
      "base" => { "ref" => "main", "sha" => MAIN_SHA, "repo" => { "full_name" => "orang-gaboets/octostate-control" } },
      "head" => { "ref" => BRANCH, "sha" => HEAD_SHA, "repo" => { "full_name" => "orang-gaboets/octostate-control" } },
      "html_url" => "https://github.com/orang-gaboets/octostate-control/pull/12"
    }])
    api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls/12/files?per_page=100&page=1",
             body: [{ "filename" => FILE, "sha" => BLOB_SHA, "status" => "added" }])
    api.stub("GET", "/repos/orang-gaboets/octostate-control/commits/#{HEAD_SHA}",
             body: { "parents" => [{ "sha" => MAIN_SHA }], "commit" => { "tree" => { "sha" => TREE_SHA } } })
    api.stub("GET", "/repos/orang-gaboets/octostate-control/git/trees/#{TREE_SHA}?recursive=1",
             body: { "truncated" => false,
                     "tree" => [{ "path" => FILE, "mode" => file_mode, "type" => "blob", "sha" => BLOB_SHA }] })
    api.stub("GET", "/repos/orang-gaboets/octostate-control/git/blobs/#{BLOB_SHA}",
             body: { "encoding" => "base64", "content" => Base64.strict_encode64(YAML_BYTES) })
    main_ref_path = "/repos/orang-gaboets/octostate-control/git/ref/heads/main"
    api.sequence("GET", main_ref_path,
                 { :status => 200, :body => { "object" => { "sha" => MAIN_SHA } } },
                 { :status => 200, :body => { "object" => { "sha" => current_main_sha } } })
    api.stub("GET", "/repos/orang-gaboets/octostate-control/git/ref/heads/#{BRANCH}",
             body: { "object" => { "sha" => branch_sha } })
  end

  def created_pull_response(base_sha: MAIN_SHA, head_sha: COMMIT_SHA, base_repo: "orang-gaboets/octostate-control",
                            head_repo: "orang-gaboets/octostate-control")
    {
      "number" => 18,
      "state" => "open",
      "base" => { "ref" => "main", "sha" => base_sha, "repo" => { "full_name" => base_repo } },
      "head" => { "ref" => BRANCH, "sha" => head_sha, "repo" => { "full_name" => head_repo } },
      "html_url" => "https://github.com/orang-gaboets/octostate-control/pull/18"
    }
  end

  def seed_publication_apis(repo_api, write_api, pull_body, file_bytes: YAML_BYTES, file_mode: "100644",
                           current_main_sha: MAIN_SHA, current_branch_sha: COMMIT_SHA)
    seed_empty_preflight(repo_api)
    main_path = "/repos/orang-gaboets/octostate-control/git/ref/heads/main"
    repo_api.sequence("GET", main_path,
                      { :status => 200, :body => { "object" => { "sha" => MAIN_SHA } } },
                      { :status => 200, :body => { "object" => { "sha" => MAIN_SHA } } },
                      { :status => 200, :body => { "object" => { "sha" => MAIN_SHA } } },
                      { :status => 200, :body => { "object" => { "sha" => current_main_sha } } })
    repo_api.stub("GET", main_path, body: { "object" => { "sha" => current_main_sha } })
    branch_path = "/repos/orang-gaboets/octostate-control/git/ref/heads/#{BRANCH}"
    repo_api.sequence("GET", branch_path,
                      { :status => 404 },
                      { :status => 200, :body => { "object" => { "sha" => COMMIT_SHA } } },
                      { :status => 200, :body => { "object" => { "sha" => current_branch_sha } } })
    repo_api.stub("GET", branch_path, body: { "object" => { "sha" => current_branch_sha } })
    repo_api.stub("GET", "/repos/orang-gaboets/octostate-control/commits/#{MAIN_SHA}",
                  body: { "commit" => { "tree" => { "sha" => MAIN_TREE_SHA } } })
    repo_api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls/18/files?per_page=100&page=1",
                  body: [{ "filename" => FILE, "sha" => BLOB_SHA, "status" => "added" }])
    repo_api.stub("GET", "/repos/orang-gaboets/octostate-control/commits/#{COMMIT_SHA}",
                  body: { "parents" => [{ "sha" => MAIN_SHA }],
                          "commit" => { "tree" => { "sha" => TREE_SHA } } })
    repo_api.stub("GET", "/repos/orang-gaboets/octostate-control/git/trees/#{TREE_SHA}?recursive=1",
                  body: { "truncated" => false,
                          "tree" => [{ "path" => FILE, "mode" => file_mode, "type" => "blob", "sha" => BLOB_SHA }] })
    repo_api.stub("GET", "/repos/orang-gaboets/octostate-control/git/blobs/#{BLOB_SHA}",
                  body: { "encoding" => "base64", "content" => Base64.strict_encode64(file_bytes) })

    write_api.stub("POST", "/repos/orang-gaboets/octostate-control/git/blobs", status: 201, body: { "sha" => BLOB_SHA })
    write_api.stub("POST", "/repos/orang-gaboets/octostate-control/git/trees", status: 201, body: { "sha" => TREE_SHA })
    write_api.stub("POST", "/repos/orang-gaboets/octostate-control/git/commits", status: 201, body: { "sha" => COMMIT_SHA })
    write_api.stub("POST", "/repos/orang-gaboets/octostate-control/git/refs", status: 201,
                   body: { "object" => { "sha" => COMMIT_SHA } })
    write_api.stub("POST", "/repos/orang-gaboets/octostate-control/pulls", status: 201, body: pull_body)
  end

  def test_authorizes_both_original_and_rerun_actors_before_inventory
    api = membership_api(:active, :active)

    assert_equal ["original", "rerunner"], BO.authorize_actors!(api, "original,rerunner")
    assert_equal 2, api.calls.length
    assert api.calls.all? { |method, path, _| method == "GET" && path.start_with?("/orgs/") }
  end

  def test_rejects_inactive_or_missing_actor_before_any_repository_read
    [:inactive, :missing].each do |state|
      api = membership_api(state, :active)

      error = assert_raises(BO::Error) { BO.authorize_actors!(api, "original,rerunner") }

      assert_match(/not an active/, error.message)
      refute api.calls.any? { |_method, path, _| path.start_with?("/repos/") }
    end
  end

  def test_rejects_empty_actor_list
    api = FakeAPI.new

    assert_raises(BO::Error) { BO.authorize_actors!(api, " , ") }
    assert_empty api.calls
  end

  def test_requires_exact_lowercase_enable_switch
    assert BO.enabled?("true")
    [nil, "", "TRUE", "True", "false", " true"].each do |value|
      refute BO.enabled?(value), "expected #{value.inspect} to stay disabled"
    end
  end

  def test_trusted_workflow_revision_must_match_current_main
    api = FakeAPI.new
    api.stub("GET", "/repos/orang-gaboets/octostate-control/git/ref/heads/main",
             body: { "object" => { "sha" => MAIN_SHA } })

    assert_equal MAIN_SHA, BO.verify_trusted_main!(api, MAIN_SHA)
    assert_equal [["GET", "/repos/orang-gaboets/octostate-control/git/ref/heads/main", nil]], api.calls
  end

  def test_trusted_workflow_revision_rejects_stale_or_invalid_sha
    api = FakeAPI.new
    api.stub("GET", "/repos/orang-gaboets/octostate-control/git/ref/heads/main",
             body: { "object" => { "sha" => MAIN_SHA } })

    assert_raises(BO::Error) { BO.verify_trusted_main!(api, "9" * 40) }
    assert_raises(BO::Error) { BO.verify_trusted_main!(api, "invalid") }
  end

  def test_accepts_reviewed_public_visible_configuration
    assert_equal DIGEST, BO.validate_generated_config!(YAML_BYTES, DIGEST)
  end

  def test_rejects_digest_mismatch_without_normalizing_generated_bytes
    assert_raises(BO::Error) { BO.validate_generated_config!(YAML_BYTES + " ", DIGEST) }
    assert_raises(BO::Error) { BO.validate_generated_config!(YAML_BYTES, "A" * 64) }
  end

  def test_rejects_invalid_encoding_bom_and_crlf
    invalid_utf8 = YAML_BYTES.dup.force_encoding(Encoding::UTF_8)
    invalid_utf8.setbyte(0, 0xff)

    [invalid_utf8, "\xEF\xBB\xBF".b + YAML_BYTES, YAML_BYTES.gsub("\n", "\r\n")].each do |bytes|
      assert_raises(BO::Error) { BO.validate_generated_config!(bytes, Digest::SHA256.hexdigest(bytes)) }
    end
  end

  def test_rejects_wrong_organization_or_missing_maintainers_team
    wrong_org = YAML_BYTES.sub("organization: orang-gaboets", "organization: other-org")
    no_team = YAML_BYTES.sub("slug: octostate-control-maintainers", "slug: another-team")

    [wrong_org, no_team].each do |bytes|
      assert_raises(BO::Error) { BO.validate_generated_config!(bytes, Digest::SHA256.hexdigest(bytes)) }
    end
  end

  def test_rejects_private_repository_secret_team_and_pending_invites
    unsafe = [
      YAML_BYTES.sub("visibility: public", "visibility: private"),
      YAML_BYTES.sub("privacy: closed", "privacy: secret"),
      YAML_BYTES.sub("members:", "invites:\n  - username: pending-user\nmembers:")
    ]

    unsafe.each do |bytes|
      assert_raises(BO::Error) { BO.validate_generated_config!(bytes, Digest::SHA256.hexdigest(bytes)) }
    end
  end

  def test_preflight_stops_if_baseline_already_exists
    api = FakeAPI.new
    api.stub("GET", "/repos/orang-gaboets/octostate-control/git/ref/heads/main",
             body: { "object" => { "sha" => MAIN_SHA } })
    api.stub("GET", "/repos/orang-gaboets/octostate-control/contents/config/organization.yaml?ref=main", body: { "sha" => BLOB_SHA })

    assert_raises(BO::Error) { BO.preflight!(api, DIGEST) }
    refute api.calls.any? { |method, _path, _| method != "GET" }
  end

  def test_preflight_accepts_empty_state_and_reads_all_prs
    api = FakeAPI.new
    seed_empty_preflight(api)

    assert_equal({ "state" => "generate", "main_sha" => MAIN_SHA }, BO.preflight!(api, DIGEST))
    assert api.calls.any? { |_method, path, _| path.include?("pulls?state=all") }
    assert api.calls.all? { |method, _path, _| method == "GET" }
  end

  def test_preflight_returns_noop_for_exact_open_one_file_pr_without_commit_count
    api = FakeAPI.new
    seed_exact_open_preflight(api)

    assert_equal({ "state" => "already_open", "main_sha" => MAIN_SHA,
                   "pull_request_url" => "https://github.com/orang-gaboets/octostate-control/pull/12" },
                 BO.preflight!(api, DIGEST))
    refute api.calls.any? { |method, _path, _| method != "GET" }
  end

  def test_preflight_rejects_exact_content_with_non_regular_file_mode
    ["100755", "120000"].each do |mode|
      api = FakeAPI.new
      seed_exact_open_preflight(api, file_mode: mode)

      assert_raises(BO::Error) { BO.preflight!(api, DIGEST) }
    end
  end

  def test_existing_open_pr_is_rejected_if_main_advances_during_audit
    api = FakeAPI.new
    seed_exact_open_preflight(api, current_main_sha: "9" * 40)

    assert_raises(BO::Error) { BO.preflight!(api, DIGEST) }
  end

  def test_existing_open_pr_is_rejected_if_fixed_branch_moves_during_audit
    api = FakeAPI.new
    seed_exact_open_preflight(api, branch_sha: COMMIT_SHA)

    assert_raises(BO::Error) { BO.preflight!(api, DIGEST) }
  end

  def test_preflight_detects_a_rename_from_the_baseline_path
    api = FakeAPI.new
    seed_empty_preflight(api)
    api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls?state=all&per_page=100&page=1", body: [{
      "number" => 13,
      "state" => "closed",
      "merged_at" => "2026-12-12T00:00:00Z",
      "head" => { "ref" => "unrelated/docs-update", "repo" => { "full_name" => "contributor/octostate-control" } }
    }])
    api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls/13/files?per_page=100&page=1",
             body: [{ "filename" => "README.md", "previous_filename" => FILE, "status" => "renamed" }])

    assert_raises(BO::Error) { BO.preflight!(api, DIGEST) }
  end

  def test_preflight_ignores_unmerged_fork_pulls_before_reading_files
    api = FakeAPI.new
    seed_empty_preflight(api)
    pulls = [
      { "number" => 13, "state" => "open",
        "head" => { "ref" => BRANCH, "repo" => { "full_name" => "contributor/octostate-control" } } },
      { "number" => 14, "state" => "closed",
        "head" => { "ref" => "contributor/baseline-change", "repo" => { "full_name" => "another-user/octostate-control" } } }
    ]
    api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls?state=all&per_page=100&page=1", body: pulls)
    api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls/13/files?per_page=100&page=1",
             body: [{ "filename" => FILE, "status" => "added" }])
    api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls/14/files?per_page=100&page=1",
             body: [{ "filename" => FILE, "status" => "added" }])

    assert_equal "generate", BO.preflight!(api, DIGEST)["state"]
    refute api.calls.any? { |_method, path, _| path.include?("/pulls/13/files") || path.include?("/pulls/14/files") }
  end

  def test_preflight_rejects_stale_closed_wrong_branch_extra_file_and_digest_mismatch
    variants = [
      { "state" => "closed", "head_ref" => BRANCH, "files" => [FILE] },
      { "state" => "open", "head_ref" => "other/bootstrap", "files" => [FILE] },
      { "state" => "open", "head_ref" => BRANCH, "files" => [FILE, "README.md"] },
      { "state" => "open", "head_ref" => BRANCH, "files" => [FILE], "file_status" => "renamed" },
      { "state" => "open", "head_ref" => BRANCH, "files" => [FILE], "digest" => "0" * 64 },
      { "state" => "open", "head_ref" => BRANCH, "files" => [FILE], "parent" => "f" * 40 },
      { "state" => "open", "head_ref" => BRANCH, "files" => [FILE], "mode" => "120000" }
    ]

    variants.each do |variant|
      api = FakeAPI.new
      seed_empty_preflight(api)
      pull = {
        "number" => 12,
        "state" => variant.fetch("state"),
        "base" => { "ref" => "main", "sha" => MAIN_SHA, "repo" => { "full_name" => "orang-gaboets/octostate-control" } },
        "head" => { "ref" => variant.fetch("head_ref"), "sha" => HEAD_SHA,
                     "repo" => { "full_name" => variant.fetch("head_repo", "orang-gaboets/octostate-control") } }
      }
      api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls?state=all&per_page=100&page=1", body: [pull])
      api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls/12/files?per_page=100&page=1",
               body: variant.fetch("files").map do |name|
                 { "filename" => name, "sha" => BLOB_SHA, "status" => variant.fetch("file_status", "added") }
               end)
      api.stub("GET", "/repos/orang-gaboets/octostate-control/commits/#{HEAD_SHA}",
               body: { "parents" => [{ "sha" => variant.fetch("parent", MAIN_SHA) }],
                       "commit" => { "tree" => { "sha" => TREE_SHA } } })
      api.stub("GET", "/repos/orang-gaboets/octostate-control/git/trees/#{TREE_SHA}?recursive=1",
               body: { "truncated" => false,
                       "tree" => [{ "path" => FILE, "mode" => variant.fetch("mode", "100644"),
                                    "type" => "blob", "sha" => BLOB_SHA }] })
      bytes = variant["digest"] ? "different reviewed content\n" : YAML_BYTES
      api.stub("GET", "/repos/orang-gaboets/octostate-control/git/blobs/#{BLOB_SHA}",
               body: { "encoding" => "base64", "content" => Base64.strict_encode64(bytes) })

      assert_raises(BO::Error) { BO.preflight!(api, DIGEST) }
      refute api.calls.any? { |method, _path, _| method != "GET" }
    end
  end

  def test_preflight_rejects_an_orphaned_fixed_branch
    api = FakeAPI.new
    seed_empty_preflight(api)
    api.stub("GET", "/repos/orang-gaboets/octostate-control/git/ref/heads/#{BRANCH}",
             body: { "object" => { "sha" => HEAD_SHA } })

    assert_raises(BO::Error) { BO.preflight!(api, DIGEST) }
  end

  def test_preflight_fails_closed_when_pr_history_cannot_be_read
    api = FakeAPI.new
    seed_empty_preflight(api)
    api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls?state=all&per_page=100&page=1", status: 403)

    assert_raises(BO::Error) { BO.preflight!(api, DIGEST) }
  end

  def test_post_generation_recheck_rejects_a_changed_main_before_writer_setup
    api = FakeAPI.new
    seed_empty_preflight(api)
    api.stub("GET", "/repos/orang-gaboets/octostate-control/git/ref/heads/main",
             body: { "object" => { "sha" => "9" * 40 } })

    error = assert_raises(BO::Error) { BO.recheck!(api, DIGEST, MAIN_SHA) }

    assert_match(/no writer token/, error.message)
    assert_equal 0, api.calls.count { |method, _path, _| method != "GET" }
  end

  def test_preflight_paginates_pull_history
    api = FakeAPI.new
    seed_empty_preflight(api)
    first_page = (1..100).map do |number|
      { "number" => number, "state" => "closed",
        "head" => { "ref" => "unrelated-#{number}", "repo" => { "full_name" => "orang-gaboets/octostate-control" } } }
    end
    api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls?state=all&per_page=100&page=1", body: first_page)
    api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls?state=all&per_page=100&page=2", body: [])
    first_page.each do |pull|
      api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls/#{pull['number']}/files?per_page=100&page=1", body: [])
    end

    assert_equal "generate", BO.preflight!(api, DIGEST)["state"]
    assert api.calls.any? { |_method, path, _| path.end_with?("page=2") }
  end

  def test_preflight_fails_closed_when_pull_file_history_hits_api_limit
    api = FakeAPI.new
    seed_empty_preflight(api)
    api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls?state=all&per_page=100&page=1",
             body: [{ "number" => 12,
                      "head" => { "ref" => "unrelated/history", "repo" => { "full_name" => "orang-gaboets/octostate-control" } } }])
    page_files = (1..100).map { |number| { "filename" => "docs/#{number}.md", "status" => "added" } }
    1.upto(30) do |page|
      api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls/12/files?per_page=100&page=#{page}",
               body: page_files)
    end

    error = assert_raises(BO::Error) { BO.preflight!(api, DIGEST) }

    assert_match(/3,000-file limit/, error.message)
    assert_equal 30, api.calls.count { |_method, path, _| path.include?("/pulls/12/files?") }
    refute api.calls.any? { |method, _path, _| method != "GET" }
  end

  def test_preflight_paginates_pull_files_before_accepting_a_branch
    api = FakeAPI.new
    seed_empty_preflight(api)
    api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls?state=all&per_page=100&page=1", body: [{
      "number" => 12,
      "state" => "open",
      "head" => { "ref" => "unrelated/docs-update", "repo" => { "full_name" => "orang-gaboets/octostate-control" } }
    }])
    first_files = (1..100).map { |number| { "filename" => "notes/#{number}.txt", "status" => "added" } }
    api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls/12/files?per_page=100&page=1", body: first_files)
    api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls/12/files?per_page=100&page=2",
             body: [{ "filename" => FILE, "sha" => BLOB_SHA, "status" => "added" }])

    error = assert_raises(BO::Error) { BO.preflight!(api, DIGEST) }

    assert_match(/Existing baseline or related pull request/, error.message)
    assert api.calls.any? { |_method, path, _| path.end_with?("page=2") }
  end

  def test_publication_rechecks_authorization_before_any_write
    read_api = membership_api(:inactive, :active)
    write_api = FakeAPI.new

    error = assert_raises(BO::Error) do
      BO.publish!(read_api, FakeAPI.new, write_api, "original,rerunner", DIGEST, MAIN_SHA, YAML_BYTES)
    end

    assert_match(/not an active/, error.message)
    assert_empty write_api.calls
  end

  def test_publication_rechecks_membership_after_preflight_before_first_write
    org_api = membership_api(:active, :active)
    org_api.sequence("GET", "/orgs/orang-gaboets/teams/octostate-control-maintainers/memberships/original",
                     { :status => 200, :body => { "state" => "active" } },
                     { :status => 200, :body => { "state" => "inactive" } })
    repo_api = FakeAPI.new
    seed_empty_preflight(repo_api)
    repo_api.stub("GET", "/repos/orang-gaboets/octostate-control/commits/#{MAIN_SHA}",
                  body: { "commit" => { "tree" => { "sha" => MAIN_TREE_SHA } } })
    write_api = FakeAPI.new

    assert_raises(BO::Error) do
      BO.publish!(org_api, repo_api, write_api, "original,rerunner", DIGEST, MAIN_SHA, YAML_BYTES)
    end
    assert_empty write_api.calls
  end

  def test_publication_creates_a_single_file_commit_and_pull_request
    org_api = membership_api(:active, :active)
    repo_api = FakeAPI.new
    write_api = FakeAPI.new
    pr_url = "https://github.com/orang-gaboets/octostate-control/pull/18"
    seed_publication_apis(repo_api, write_api, created_pull_response)

    result = BO.publish!(org_api, repo_api, write_api, "original,rerunner", DIGEST, MAIN_SHA, YAML_BYTES)

    assert_equal({ "state" => "created", "pull_request_url" => pr_url }, result)
    assert_equal ["POST"] * 5, write_api.calls.map(&:first)
    assert write_api.calls.all? { |_method, path, _| path.start_with?("/repos/orang-gaboets/octostate-control/") }
    tree_body = write_api.calls.find { |_method, path, _| path.end_with?("/git/trees") }.last
    assert_equal MAIN_TREE_SHA, tree_body["base_tree"]
    assert_equal [{ "path" => FILE, "mode" => "100644", "type" => "blob", "sha" => BLOB_SHA }], tree_body["tree"]
    commit_body = write_api.calls.find { |_method, path, _| path.end_with?("/git/commits") }.last
    assert_equal [MAIN_SHA], commit_body["parents"]
    assert_equal "main", write_api.calls.last.last["base"]
    assert_equal BRANCH, write_api.calls.last.last["head"]
    assert org_api.calls.length >= 4
    assert repo_api.calls.any? { |_method, path, _| path == "/repos/orang-gaboets/octostate-control/pulls/18/files?per_page=100&page=1" }
    assert repo_api.calls.any? { |_method, path, _| path == "/repos/orang-gaboets/octostate-control/git/trees/#{TREE_SHA}?recursive=1" }
  end

  def test_publication_rejects_a_created_pull_request_based_on_a_different_main_sha
    org_api = membership_api(:active, :active)
    repo_api = FakeAPI.new
    write_api = FakeAPI.new
    seed_publication_apis(repo_api, write_api, created_pull_response(base_sha: "9" * 40))

    error = assert_raises(BO::Error) do
      BO.publish!(org_api, repo_api, write_api, "original,rerunner", DIGEST, MAIN_SHA, YAML_BYTES)
    end

    assert_match(/triage/, error.message)
    assert_equal 5, write_api.calls.length
    refute write_api.calls.any? { |method, _path, _| method == "DELETE" }
  end

  def test_publication_rejects_created_pull_with_unexpected_head_repository_or_contents
    variants = [
      { "pull" => created_pull_response(head_sha: "9" * 40), "file_bytes" => YAML_BYTES },
      { "pull" => created_pull_response(head_repo: "untrusted/octostate-control"), "file_bytes" => YAML_BYTES },
      { "pull" => created_pull_response, "file_bytes" => "unreviewed content\n" },
      { "pull" => created_pull_response, "file_bytes" => YAML_BYTES, "file_mode" => "100755" }
    ]

    variants.each do |variant|
      org_api = membership_api(:active, :active)
      repo_api = FakeAPI.new
      write_api = FakeAPI.new
      seed_publication_apis(repo_api, write_api, variant.fetch("pull"),
                            file_bytes: variant.fetch("file_bytes"), file_mode: variant.fetch("file_mode", "100644"))

      error = assert_raises(BO::Error) do
        BO.publish!(org_api, repo_api, write_api, "original,rerunner", DIGEST, MAIN_SHA, YAML_BYTES)
      end

      assert_match(/triage/, error.message)
      assert_equal 5, write_api.calls.length
      refute write_api.calls.any? { |method, _path, _| method == "DELETE" }
    end
  end

  def test_publication_stops_if_main_or_branch_moves_after_pull_creation
    variants = [
      { "current_main_sha" => "9" * 40 },
      { "current_branch_sha" => "8" * 40 }
    ]

    variants.each do |variant|
      org_api = membership_api(:active, :active)
      repo_api = FakeAPI.new
      write_api = FakeAPI.new
      seed_publication_apis(repo_api, write_api, created_pull_response,
                            current_main_sha: variant.fetch("current_main_sha", MAIN_SHA),
                            current_branch_sha: variant.fetch("current_branch_sha", COMMIT_SHA))

      error = assert_raises(BO::Error) do
        BO.publish!(org_api, repo_api, write_api, "original,rerunner", DIGEST, MAIN_SHA, YAML_BYTES)
      end

      assert_match(/changed/, error.message)
      assert_equal 5, write_api.calls.length
      refute write_api.calls.any? { |method, _path, _| method == "DELETE" }
    end
  end

  def test_publication_stops_if_main_changed_before_writing
    org_api = membership_api(:active, :active)
    repo_api = FakeAPI.new
    repo_api.stub("GET", "/repos/orang-gaboets/octostate-control/git/ref/heads/main",
                  body: { "object" => { "sha" => "9" * 40 } })
    repo_api.stub("GET", "/repos/orang-gaboets/octostate-control/contents/config/organization.yaml?ref=main", status: 404)
    repo_api.stub("GET", "/repos/orang-gaboets/octostate-control/pulls?state=all&per_page=100&page=1", body: [])
    repo_api.stub("GET", "/repos/orang-gaboets/octostate-control/git/ref/heads/#{BRANCH}", status: 404)
    write_api = FakeAPI.new

    assert_raises(BO::Error) do
      BO.publish!(org_api, repo_api, write_api, "original,rerunner", DIGEST, MAIN_SHA, YAML_BYTES)
    end
    assert_empty write_api.calls
  end

  def test_publication_stops_if_main_advances_after_initial_preflight
    org_api = membership_api(:active, :active)
    repo_api = FakeAPI.new
    seed_empty_preflight(repo_api)
    repo_api.sequence("GET", "/repos/orang-gaboets/octostate-control/git/ref/heads/main",
                      { :status => 200, :body => { "object" => { "sha" => MAIN_SHA } } },
                      { :status => 200, :body => { "object" => { "sha" => "9" * 40 } } })
    repo_api.stub("GET", "/repos/orang-gaboets/octostate-control/commits/#{MAIN_SHA}",
                  body: { "commit" => { "tree" => { "sha" => MAIN_TREE_SHA } } })
    write_api = FakeAPI.new

    assert_raises(BO::Error) do
      BO.publish!(org_api, repo_api, write_api, "original,rerunner", DIGEST, MAIN_SHA, YAML_BYTES)
    end
    assert_empty write_api.calls
  end

  def test_publication_stops_if_main_advances_after_branch_creation
    org_api = membership_api(:active, :active)
    repo_api = FakeAPI.new
    seed_empty_preflight(repo_api)
    repo_api.sequence("GET", "/repos/orang-gaboets/octostate-control/git/ref/heads/main",
                      { :status => 200, :body => { "object" => { "sha" => MAIN_SHA } } },
                      { :status => 200, :body => { "object" => { "sha" => MAIN_SHA } } },
                      { :status => 200, :body => { "object" => { "sha" => "9" * 40 } } })
    repo_api.stub("GET", "/repos/orang-gaboets/octostate-control/commits/#{MAIN_SHA}",
                  body: { "commit" => { "tree" => { "sha" => MAIN_TREE_SHA } } })
    write_api = FakeAPI.new
    write_api.stub("POST", "/repos/orang-gaboets/octostate-control/git/blobs", status: 201, body: { "sha" => BLOB_SHA })
    write_api.stub("POST", "/repos/orang-gaboets/octostate-control/git/trees", status: 201, body: { "sha" => TREE_SHA })
    write_api.stub("POST", "/repos/orang-gaboets/octostate-control/git/commits", status: 201, body: { "sha" => COMMIT_SHA })
    write_api.stub("POST", "/repos/orang-gaboets/octostate-control/git/refs", status: 201,
                   body: { "object" => { "sha" => COMMIT_SHA } })

    assert_raises(BO::Error) do
      BO.publish!(org_api, repo_api, write_api, "original,rerunner", DIGEST, MAIN_SHA, YAML_BYTES)
    end
    assert_equal 4, write_api.calls.length
    refute write_api.calls.any? { |_method, path, _| path.end_with?("/pulls") }
  end

  def test_publication_stops_if_its_new_branch_disappears_before_pr_creation
    org_api = membership_api(:active, :active)
    repo_api = FakeAPI.new
    seed_empty_preflight(repo_api)
    repo_api.sequence("GET", "/repos/orang-gaboets/octostate-control/git/ref/heads/#{BRANCH}",
                      { :status => 404 }, { :status => 404 })
    repo_api.stub("GET", "/repos/orang-gaboets/octostate-control/commits/#{MAIN_SHA}",
                  body: { "commit" => { "tree" => { "sha" => MAIN_TREE_SHA } } })
    write_api = FakeAPI.new
    write_api.stub("POST", "/repos/orang-gaboets/octostate-control/git/blobs", status: 201, body: { "sha" => BLOB_SHA })
    write_api.stub("POST", "/repos/orang-gaboets/octostate-control/git/trees", status: 201, body: { "sha" => TREE_SHA })
    write_api.stub("POST", "/repos/orang-gaboets/octostate-control/git/commits", status: 201, body: { "sha" => COMMIT_SHA })
    write_api.stub("POST", "/repos/orang-gaboets/octostate-control/git/refs", status: 201,
                   body: { "object" => { "sha" => COMMIT_SHA } })

    assert_raises(BO::Error) do
      BO.publish!(org_api, repo_api, write_api, "original,rerunner", DIGEST, MAIN_SHA, YAML_BYTES)
    end
    assert_equal 4, write_api.calls.length
    refute write_api.calls.any? { |_method, path, _| path.end_with?("/pulls") }
  end

  def test_ref_creation_conflict_stops_without_retry_or_deletion
    org_api = membership_api(:active, :active)
    repo_api = FakeAPI.new
    seed_empty_preflight(repo_api)
    repo_api.stub("GET", "/repos/orang-gaboets/octostate-control/commits/#{MAIN_SHA}",
                  body: { "commit" => { "tree" => { "sha" => MAIN_TREE_SHA } } })
    write_api = FakeAPI.new
    write_api.stub("POST", "/repos/orang-gaboets/octostate-control/git/blobs", status: 201, body: { "sha" => BLOB_SHA })
    write_api.stub("POST", "/repos/orang-gaboets/octostate-control/git/trees", status: 201, body: { "sha" => TREE_SHA })
    write_api.stub("POST", "/repos/orang-gaboets/octostate-control/git/commits", status: 201, body: { "sha" => COMMIT_SHA })
    write_api.stub("POST", "/repos/orang-gaboets/octostate-control/git/refs", status: 422, body: {})

    assert_raises(BO::Error) do
      BO.publish!(org_api, repo_api, write_api, "original,rerunner", DIGEST, MAIN_SHA, YAML_BYTES)
    end
    assert_equal 4, write_api.calls.length
    refute write_api.calls.any? { |method, path, _| method == "DELETE" || path.end_with?("/pulls") }
  end

  def test_prepare_captures_cli_output_only_in_runner_temp_with_restricted_files
    Dir.mktmpdir("bootstrap-test-") do |tmpdir|
      fixture_path = File.join(tmpdir, "fixture.yaml")
      child_env_capture_path = File.join(tmpdir, "child-env.txt")
      binary = File.join(tmpdir, "octostate")
      File.binwrite(fixture_path, YAML_BYTES)
      File.write(binary, <<~RUBY)
        #!/usr/bin/env ruby
        File.open(ENV.fetch("TEST_CHILD_ENV_CAPTURE_PATH"), "a") do |capture|
          operation = ARGV[1]
          digest = ENV.key?("BOOTSTRAP_APPROVED_SHA256") ? "present" : "absent"
          capture.puts("\#{operation}=\#{digest}")
        end
        if ARGV[1] == "sync-from-live"
          STDOUT.binmode
          STDOUT.write(File.binread(ENV.fetch("TEST_FIXTURE_PATH")))
          STDERR.write("sensitive organization diagnostic\\n")
        else
          STDOUT.write("{\\\"valid\\\":true,\\\"detail\\\":\\\"private output\\\"}\\n")
          STDERR.write("private validation detail\\n")
        end
      RUBY
      File.chmod(0700, binary)
      old_runner_temp = ENV["RUNNER_TEMP"]
      old_fixture_path = ENV["TEST_FIXTURE_PATH"]
      old_child_env_capture_path = ENV["TEST_CHILD_ENV_CAPTURE_PATH"]
      old_approved_digest = ENV["BOOTSTRAP_APPROVED_SHA256"]
      ENV["RUNNER_TEMP"] = tmpdir
      ENV["TEST_FIXTURE_PATH"] = fixture_path
      ENV["TEST_CHILD_ENV_CAPTURE_PATH"] = child_env_capture_path
      ENV["BOOTSTRAP_APPROVED_SHA256"] = "test-only-sentinel"
      out, err = capture_io do
        @prepared_config = BO.prepare!(binary, File.join(tmpdir, "octostate-bootstrap"), "read-only-token", DIGEST)
      end

      assert_empty out
      assert_empty err
      assert_equal YAML_BYTES, File.binread(@prepared_config)
      assert_equal 0600, File.stat(@prepared_config).mode & 0777
      assert_equal 0600, File.stat(File.join(tmpdir, "octostate-bootstrap", "generation.stderr")).mode & 0777
      assert_equal "sensitive organization diagnostic\n", File.read(File.join(tmpdir, "octostate-bootstrap", "generation.stderr"))
      assert_includes File.read(File.join(tmpdir, "octostate-bootstrap", "validation.stdout")), "private output"
      assert_equal ["sync-from-live=absent", "validate=absent"], File.readlines(child_env_capture_path, chomp: true)
    ensure
      old_runner_temp ? ENV["RUNNER_TEMP"] = old_runner_temp : ENV.delete("RUNNER_TEMP")
      old_fixture_path ? ENV["TEST_FIXTURE_PATH"] = old_fixture_path : ENV.delete("TEST_FIXTURE_PATH")
      old_child_env_capture_path ? ENV["TEST_CHILD_ENV_CAPTURE_PATH"] = old_child_env_capture_path : ENV.delete("TEST_CHILD_ENV_CAPTURE_PATH")
      old_approved_digest ? ENV["BOOTSTRAP_APPROVED_SHA256"] = old_approved_digest : ENV.delete("BOOTSTRAP_APPROVED_SHA256")
    end
  end

  def test_github_api_rejects_non_repository_and_mutating_routes
    transport = proc { |_method, _path, _body| raise "transport should not be called" }
    api = BO::GitHubAPI.new("test-token", transport)

    assert_raises(BO::Error) { api.request("POST", "/orgs/orang-gaboets/repos", {}) }
    assert_raises(BO::Error) { api.request("PATCH", "/repos/orang-gaboets/octostate-control", {}) }
    assert_raises(BO::Error) { api.request("GET", "https://example.com/private") }
  end

  def test_workflow_is_manual_main_only_and_mints_a_repo_scoped_writer_late
    workflow_path = File.expand_path("../workflows/bootstrap-organization.yml", __dir__)
    workflow_source = File.read(workflow_path)
    workflow = YAML.safe_load(workflow_source)
    triggers = workflow["on"] || workflow[true]
    job = workflow.fetch("jobs").fetch("bootstrap")
    steps = job.fetch("steps")
    names = steps.map { |step| step["name"] }
    reader = steps.find { |step| step["id"] == "organization-token" }
    writer = steps.find { |step| step["id"] == "writer-token" }
    reader_revision_check = steps.find { |step| step["id"] == "trust-before-reader" }
    writer_revision_check = steps.find { |step| step["id"] == "trust-before-writer" }
    existing_pull_summary = steps.find { |step| step["name"] == "Summarize an existing pull request" }
    writer_permissions = writer.fetch("with").select { |key, _| key.start_with?("permission-") }

    assert_equal ["workflow_dispatch"], triggers.keys
    assert_equal "github.ref == 'refs/heads/main' && vars.BOOTSTRAP_ENABLED == 'true'", job["if"]
    assert_equal({ "contents" => "read", "pull-requests" => "read" }, job["permissions"])
    assert_equal({ "OCTOSTATE_VERSION" => "1.3.0",
                   "OCTOSTATE_SHA256" => "bd3c44424194704c9302549959b882fb67a017e194a6b68e1d94e3a8af84c02d" },
                 job.fetch("env"))
    assert_operator names.index("Authorize original and rerun actors"), :<, names.index("Audit main and bootstrap pull request history")
    assert_operator names.index("Audit main and bootstrap pull request history"), :<, names.index("Generate, privately review, and validate configuration")
    assert_operator names.index("Generate, privately review, and validate configuration"), :<, names.index("Recheck main and pull request history after generation")
    assert_operator names.index("Recheck main and pull request history after generation"), :<, names.index("Reauthorize original and rerun actors before repository write")
    assert_operator names.index("Reauthorize original and rerun actors before repository write"), :<, names.index("Mint control-repository writer token")
    assert_operator names.index("Mint control-repository writer token"), :<, names.index("Publish one-file baseline pull request")
    assert_equal "octostate-control", writer.fetch("with").fetch("repositories")
    assert_equal({ "permission-contents" => "write", "permission-pull-requests" => "write" }, writer_permissions)
    assert_equal({ "permission-members" => "read", "permission-metadata" => "read" },
                 reader.fetch("with").select { |key, _| key.start_with?("permission-") })
    assert steps.select { |step| step["uses"] }.all? { |step| step["uses"].match?(/@[0-9a-f]{40}\z/) }
    checkout = steps.find { |step| step["name"] == "Check out trusted main workflow" }
    assert_equal "${{ github.sha }}", checkout.fetch("with").fetch("ref")
    assert_equal false, checkout.fetch("with").fetch("persist-credentials")
    download = steps.find { |step| step["name"] == "Download and verify Octostate" }.fetch("run")
    cleanup = steps.find { |step| step["name"] == "Remove private runner files" }.fetch("run")
    assert_includes download, 'octostate_${OCTOSTATE_VERSION}_linux_amd64.tar.gz'
    assert_includes download, 'releases/download/v${OCTOSTATE_VERSION}/octostate_${OCTOSTATE_VERSION}_linux_amd64.tar.gz'
    assert_includes download, '"$OCTOSTATE_SHA256"'
    refute_includes download, "1.3.0"
    refute_includes download, "bd3c44424194704c9302549959b882fb67a017e194a6b68e1d94e3a8af84c02d"
    assert_includes cleanup, '"$RUNNER_TEMP/octostate_${OCTOSTATE_VERSION}_linux_amd64.tar.gz"'
    assert_includes workflow_source, "uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1"
    assert_includes workflow_source, "uses: actions/create-github-app-token@f418cff399f7aef4c2f0ad47e25ca7a6abbdd6fc # v3.4.0"
    assert_includes workflow_source, "uses: ruby/setup-ruby@d04e0ade5751d863a3a446549819cebffb0a6973 # untagged commit d04e0ad: Add ruby-4.1.0-preview2"
    assert_equal "ruby .github/scripts/bootstrap_organization.rb verify-main", reader_revision_check["run"]
    assert_equal "ruby .github/scripts/bootstrap_organization.rb verify-main", writer_revision_check["run"]
    assert_operator names.index(reader_revision_check["name"]), :<, names.index("Mint read-only organization discovery token")
    assert_operator names.index(writer_revision_check["name"]), :<, names.index("Mint control-repository writer token")
    assert_includes existing_pull_summary["if"], "steps.publish.outputs.state == 'already_open'"
    assert_includes existing_pull_summary.fetch("env").fetch("PULL_REQUEST_URL"), "steps.publish.outputs.pull_request_url"
  end

  def test_pull_request_body_uses_the_workflow_octostate_version
    old_version = ENV["OCTOSTATE_VERSION"]
    ENV.delete("OCTOSTATE_VERSION")
    assert_equal "1.3.0", BO.send(:octostate_version)

    ENV["OCTOSTATE_VERSION"] = "9.9.9"
    assert_equal "9.9.9", BO.send(:octostate_version)
    assert_includes BO.send(:pull_request_body), "Octostate v9.9.9"
  ensure
    old_version ? ENV["OCTOSTATE_VERSION"] = old_version : ENV.delete("OCTOSTATE_VERSION")
  end
end
