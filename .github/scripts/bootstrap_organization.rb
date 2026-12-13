# frozen_string_literal: true

require "base64"
require "digest"
require "fileutils"
require "json"
require "net/http"
require "open3"
require "uri"
require "yaml"

module BootstrapOrganization
  ORG = "orang-gaboets".freeze
  REPOSITORY = "octostate-control".freeze
  TEAM = "octostate-control-maintainers".freeze
  CONFIG_PATH = "config/organization.yaml".freeze
  BRANCH = "bootstrap/organization-baseline".freeze
  APPROVED_REPOSITORY_VISIBILITY = "public".freeze
  APPROVED_TEAM_PRIVACY = "closed".freeze
  API_ROOT = "/repos/#{ORG}/#{REPOSITORY}".freeze

  class Error < StandardError; end

  class GitHubAPI
    Response = Struct.new(:status, :body)

    def initialize(token, transport = nil)
      raise Error, "A required GitHub credential is unavailable." if token.nil? || token.empty?

      @token = token
      @transport = transport
    end

    def request(method, path, body = nil)
      unless allowed_request?(method, path)
        raise Error, "Bootstrap attempted an unsupported GitHub API operation."
      end

      return @transport.call(method, path, body) if @transport

      uri = URI("https://api.github.com#{path}")
      request = method == "GET" ? Net::HTTP::Get.new(uri) : Net::HTTP::Post.new(uri)
      request["Authorization"] = "Bearer #{@token}"
      request["Accept"] = "application/vnd.github+json"
      request["X-GitHub-Api-Version"] = "2022-11-28"
      request["User-Agent"] = "octostate-control-bootstrap"
      request["Content-Type"] = "application/json" if method == "POST"
      request.body = JSON.generate(body) if method == "POST"

      http = Net::HTTP.new(uri.host, uri.port)
      http.use_ssl = true
      http.open_timeout = 15
      http.read_timeout = 60
      response = http.start { |connection| connection.request(request) }
      parsed_body = begin
        JSON.parse(response.body.to_s)
      rescue JSON::ParserError
        nil
      end
      Response.new(response.code.to_i, parsed_body)
    rescue Error
      raise
    rescue StandardError
      raise Error, "A required GitHub request failed; bootstrap stopped."
    end

    private

    def allowed_request?(method, path)
      return false unless path.is_a?(String) && path.start_with?("/") && !path.start_with?("//")

      if method == "GET"
        return true if path.match?(%r{\A/orgs/#{ORG}/teams/#{TEAM}/memberships/[A-Za-z0-9_%+\-]+\z})
        return true if path == "#{API_ROOT}/git/ref/heads/main"
        return true if path == "#{API_ROOT}/git/ref/heads/#{BRANCH}"
        return true if path == "#{API_ROOT}/contents/#{CONFIG_PATH}?ref=main"
        return true if path.match?(%r{\A#{API_ROOT}/pulls\?state=all&per_page=100&page=[1-9][0-9]*\z})
        return true if path.match?(%r{\A#{API_ROOT}/pulls/[1-9][0-9]*/files\?per_page=100&page=[1-9][0-9]*\z})
        return true if path.match?(%r{\A#{API_ROOT}/commits/[0-9a-f]{40,64}\z})
        return true if path.match?(%r{\A#{API_ROOT}/git/blobs/[0-9a-f]{40,64}\z})
        return true if path.match?(%r{\A#{API_ROOT}/git/trees/[0-9a-f]{40,64}\?recursive=1\z})
      elsif method == "POST"
        return ["#{API_ROOT}/git/blobs", "#{API_ROOT}/git/trees", "#{API_ROOT}/git/commits",
                "#{API_ROOT}/git/refs", "#{API_ROOT}/pulls"].include?(path)
      end

      false
    end
  end

  def self.enabled?(value)
    value == "true"
  end

  def self.gate!
    raise Error, "Bootstrap is disabled; set BOOTSTRAP_ENABLED to exact lowercase true only after setup review." unless enabled?(ENV["BOOTSTRAP_ENABLED"])
  end

  def self.verify_trusted_main!(api, execution_sha)
    unless execution_sha.is_a?(String) && execution_sha.match?(/\A[0-9a-f]{40,64}\z/)
      raise Error, "The workflow revision could not be verified; bootstrap stopped before credentials were minted."
    end

    main_ref = json_body!(api.request("GET", "#{API_ROOT}/git/ref/heads/main"))
    unless main_ref.dig("object", "sha") == execution_sha
      raise Error, "The workflow revision is no longer the current main revision; bootstrap stopped before credentials were minted."
    end

    execution_sha
  rescue Error
    raise
  rescue StandardError
    raise Error, "The workflow revision could not be verified; bootstrap stopped before credentials were minted."
  end

  def self.expected_digest!(value)
    unless value.is_a?(String) && value.match?(/\A[0-9a-f]{64}\z/)
      raise Error, "The private approved SHA-256 setting is missing or malformed."
    end

    value
  end

  def self.secure_equal?(left, right)
    return false unless left.is_a?(String) && right.is_a?(String) && left.bytesize == right.bytesize

    difference = 0
    left.bytes.zip(right.bytes) { |a, b| difference |= a ^ b }
    difference.zero?
  end

  def self.authorize_actors!(api, actors)
    logins = actors.is_a?(String) ? actors.split(",") : Array(actors)
    logins = logins.map { |login| login.to_s.strip }.reject(&:empty?).uniq
    raise Error, "The workflow actor could not be identified; bootstrap stopped." if logins.empty?

    logins.each do |login|
      encoded_login = URI.encode_www_form_component(login)
      path = "/orgs/#{ORG}/teams/#{TEAM}/memberships/#{encoded_login}"
      response = api.request("GET", path)
      unless response && response.status == 200 && response.body.is_a?(Hash) && response.body["state"] == "active"
        raise Error, "A workflow actor is not an active #{TEAM} member; bootstrap stopped."
      end
    end

    logins
  rescue Error
    raise
  rescue StandardError
    raise Error, "Actor authorization could not be confirmed; bootstrap stopped."
  end

  def self.validate_generated_config!(bytes, approved_digest)
    approved_digest = expected_digest!(approved_digest)
    unless bytes.is_a?(String)
      raise Error, "Generated configuration is not valid UTF-8 YAML."
    end

    yaml_bytes = bytes.dup.force_encoding(Encoding::UTF_8)
    if !yaml_bytes.valid_encoding? || yaml_bytes.start_with?("\xEF\xBB\xBF") || yaml_bytes.include?("\r") || !yaml_bytes.end_with?("\n")
      raise Error, "Generated configuration does not use the approved UTF-8 and LF format."
    end

    actual_digest = Digest::SHA256.hexdigest(bytes)
    unless secure_equal?(actual_digest, approved_digest)
      raise Error, "Generated configuration does not match the privately approved SHA-256."
    end

    config = YAML.safe_load(yaml_bytes)
    unless config.is_a?(Hash) && config["organization"] == ORG
      raise Error, "Generated configuration does not satisfy the reviewed public-baseline policy."
    end

    members = config["members"]
    repositories = config["repositories"]
    teams = config["teams"]
    unless members.is_a?(Array) && !members.empty? && repositories.is_a?(Array) && !repositories.empty? &&
           teams.is_a?(Array) && !teams.empty?
      raise Error, "Generated configuration does not satisfy the reviewed public-baseline policy."
    end

    if config.key?("invites") && config["invites"] != []
      raise Error, "Generated configuration does not satisfy the reviewed public-baseline policy."
    end

    unless repositories.all? { |repository| repository.is_a?(Hash) && repository["visibility"] == APPROVED_REPOSITORY_VISIBILITY }
      raise Error, "Generated configuration does not satisfy the reviewed public-baseline policy."
    end

    unless teams.all? { |team| team.is_a?(Hash) && team["privacy"] == APPROVED_TEAM_PRIVACY }
      raise Error, "Generated configuration does not satisfy the reviewed public-baseline policy."
    end

    maintainers_team = teams.find { |team| team["slug"] == TEAM }
    unless maintainers_team
      raise Error, "Generated configuration does not include the required maintainers team."
    end

    actual_digest
  rescue Error
    raise
  rescue StandardError
    raise Error, "Generated configuration does not satisfy the reviewed public-baseline policy."
  end

  def self.prepare!(binary, work_dir, token, approved_digest)
    expected_digest!(approved_digest)
    if token.nil? || token.empty?
      raise Error, "The read-only organization discovery credential is unavailable."
    end
    unless binary.is_a?(String) && File.basename(binary) == "octostate" && work_dir.is_a?(String)
      raise Error, "The pinned Octostate executable or private workspace is unavailable."
    end

    runner_temp = File.expand_path(ENV.fetch("RUNNER_TEMP", "/tmp"))
    private_dir = File.expand_path(work_dir)
    unless private_dir.start_with?(runner_temp + File::SEPARATOR)
      raise Error, "The private bootstrap workspace is outside the runner temporary directory."
    end

    FileUtils.mkdir_p(runner_temp)
    Dir.mkdir(private_dir, 0700)
    config_dir = File.join(private_dir, "config")
    Dir.mkdir(config_dir, 0700)

    generated, generation_error, generation_status = Open3.capture3(
      { "OCTOSTATE_GITHUB_TOKEN" => token, "BOOTSTRAP_APPROVED_SHA256" => nil }, binary, "config", "sync-from-live",
      "--mode", "bootstrap", "--org", ORG, "--config-dir", config_dir, :binmode => true
    )
    write_private(File.join(private_dir, "generation.stderr"), generation_error)
    unless generation_status.success?
      write_private(File.join(private_dir, "generation.stdout"), generated)
      raise Error, "Octostate generation failed; no configuration was published."
    end

    validate_generated_config!(generated, approved_digest)
    config_path = File.join(config_dir, "organization.yaml")
    write_private(config_path, generated)

    validation, validation_error, validation_status = Open3.capture3(
      { "OCTOSTATE_GITHUB_TOKEN" => nil, "BOOTSTRAP_APPROVED_SHA256" => nil }, binary, "config", "validate",
      "--config-dir", config_dir, :binmode => true
    )
    write_private(File.join(private_dir, "validation.stdout"), validation)
    write_private(File.join(private_dir, "validation.stderr"), validation_error)
    unless validation_status.success?
      raise Error, "Octostate offline validation failed; no configuration was published."
    end

    config_path
  rescue Error
    raise
  rescue StandardError
    raise Error, "Octostate generation or offline validation failed; no configuration was published."
  end

  def self.write_private(path, bytes)
    File.open(path, "wb", 0600) { |file| file.write(bytes) }
  end
  private_class_method :write_private

  def self.preflight!(api, approved_digest, allow_branch_sha: nil)
    expected_digest!(approved_digest)
    main_response = api.request("GET", "#{API_ROOT}/git/ref/heads/main")
    main_ref = json_body!(main_response)
    main_sha = main_ref.dig("object", "sha")
    unless main_sha.is_a?(String) && main_sha.match?(/\A[0-9a-f]{40,64}\z/)
      raise Error, "The current main revision could not be verified; bootstrap stopped."
    end

    baseline_response = api.request("GET", "#{API_ROOT}/contents/#{CONFIG_PATH}?ref=main")
    if baseline_response && baseline_response.status == 200
      raise Error, "A baseline configuration already exists; bootstrap will not replace it."
    elsif !baseline_response || baseline_response.status != 404
      raise Error, "The current baseline state could not be verified; bootstrap stopped."
    end

    relevant_pulls = []
    list_all_pulls(api).each do |pull|
      unless pull.is_a?(Hash)
        raise Error, "Pull request history could not be verified; bootstrap stopped."
      end

      same_repository = pull.dig("head", "repo", "full_name") == "#{ORG}/#{REPOSITORY}"
      next unless same_repository || !pull["merged_at"].nil?

      number = pull["number"]
      unless number.is_a?(Integer) && number.positive?
        raise Error, "Pull request history could not be verified; bootstrap stopped."
      end

      files = list_pull_files(api, number)
      head_ref = pull.dig("head", "ref")
      touches_baseline = files.any? do |file|
        file["filename"] == CONFIG_PATH || file["previous_filename"] == CONFIG_PATH
      end
      relevant_pulls << [pull, files] if (same_repository && head_ref == BRANCH) || touches_baseline
    end

    if relevant_pulls.length == 1
      pull, files = relevant_pulls.first
      if exact_open_baseline_pull?(api, pull, files, main_sha, approved_digest)
        verify_exact_open_pull_current!(api, pull, main_sha)
        return {
          "state" => "already_open",
          "main_sha" => main_sha,
          "pull_request_url" => pull["html_url"]
        }
      end
    end
    unless relevant_pulls.empty?
      raise Error, "Existing baseline or related pull request requires maintainer triage; bootstrap made no changes."
    end

    branch_response = api.request("GET", "#{API_ROOT}/git/ref/heads/#{BRANCH}")
    if branch_response && branch_response.status == 200
      branch_sha = branch_response.body.is_a?(Hash) ? branch_response.body.dig("object", "sha") : nil
      unless allow_branch_sha && branch_sha == allow_branch_sha
        raise Error, "An orphaned bootstrap branch requires maintainer triage; bootstrap made no changes."
      end
    elsif !branch_response || branch_response.status != 404 || allow_branch_sha
      raise Error, "The bootstrap branch state could not be verified; bootstrap stopped."
    end

    { "state" => "generate", "main_sha" => main_sha }
  rescue Error
    raise
  rescue StandardError
    raise Error, "A required repository preflight could not be completed; bootstrap stopped."
  end

  def self.recheck!(api, approved_digest, expected_main_sha)
    unless expected_main_sha.is_a?(String) && expected_main_sha.match?(/\A[0-9a-f]{40,64}\z/)
      raise Error, "The expected main revision could not be verified; bootstrap stopped."
    end

    result = preflight!(api, approved_digest)
    if result["state"] == "generate" && result["main_sha"] != expected_main_sha
      raise Error, "main changed during generation; no writer token or repository write was made."
    end

    result
  end

  def self.json_body!(response)
    unless response && response.status == 200 && response.body.is_a?(Hash)
      raise Error, "A required GitHub read failed; bootstrap stopped."
    end

    response.body
  end
  private_class_method :json_body!

  def self.list_all_pulls(api)
    page = 1
    pulls = []
    loop do
      path = "#{API_ROOT}/pulls?state=all&per_page=100&page=#{page}"
      response = api.request("GET", path)
      unless response && response.status == 200 && response.body.is_a?(Array)
        raise Error, "Pull request history could not be verified; bootstrap stopped."
      end

      pulls.concat(response.body)
      break if response.body.length < 100

      page += 1
    end
    pulls
  end
  private_class_method :list_all_pulls

  def self.list_pull_files(api, number)
    page = 1
    files = []
    loop do
      path = "#{API_ROOT}/pulls/#{number}/files?per_page=100&page=#{page}"
      response = api.request("GET", path)
      unless response && response.status == 200 && response.body.is_a?(Array)
        raise Error, "Pull request files could not be verified; bootstrap stopped."
      end

      files.concat(response.body)
      if files.length >= 3000
        raise Error, "Pull request file history reached GitHub's 3,000-file limit; bootstrap stopped."
      end
      break if response.body.length < 100

      page += 1
    end
    files
  end
  private_class_method :list_pull_files

  def self.verify_exact_open_pull_current!(api, pull, main_sha)
    current_main = json_body!(api.request("GET", "#{API_ROOT}/git/ref/heads/main"))
    unless current_main.dig("object", "sha") == main_sha
      raise Error, "main changed while checking the existing pull request; bootstrap stopped for triage."
    end

    branch_response = api.request("GET", "#{API_ROOT}/git/ref/heads/#{BRANCH}")
    unless branch_response && branch_response.status == 200 && branch_response.body.is_a?(Hash) &&
           branch_response.body.dig("object", "sha") == pull.dig("head", "sha")
      raise Error, "The existing bootstrap branch changed during preflight; bootstrap stopped for triage."
    end
  end
  private_class_method :verify_exact_open_pull_current!

  def self.exact_open_baseline_pull?(api, pull, files, main_sha, approved_digest)
    return false unless pull["state"] == "open"
    return false unless pull.dig("base", "ref") == "main" && pull.dig("base", "sha") == main_sha
    return false unless pull.dig("head", "ref") == BRANCH
    return false unless pull.dig("base", "repo", "full_name") == "#{ORG}/#{REPOSITORY}"
    return false unless pull.dig("head", "repo", "full_name") == "#{ORG}/#{REPOSITORY}"
    return false unless files.length == 1 && files.first["filename"] == CONFIG_PATH && files.first["status"] == "added"

    head_sha = pull.dig("head", "sha")
    blob_sha = files.first["sha"]
    return false unless head_sha.is_a?(String) && head_sha.match?(/\A[0-9a-f]{40,64}\z/)
    return false unless blob_sha.is_a?(String) && blob_sha.match?(/\A[0-9a-f]{40,64}\z/)

    commit_response = api.request("GET", "#{API_ROOT}/commits/#{head_sha}")
    commit = json_body!(commit_response)
    parents = commit["parents"]
    return false unless parents.is_a?(Array) && parents.length == 1 && parents.first["sha"] == main_sha

    tree_sha = commit.dig("commit", "tree", "sha")
    return false unless tree_sha.is_a?(String) && tree_sha.match?(/\A[0-9a-f]{40,64}\z/)

    tree_response = api.request("GET", "#{API_ROOT}/git/trees/#{tree_sha}?recursive=1")
    tree = json_body!(tree_response)
    tree_entries = tree["tree"]
    return false unless tree["truncated"] == false && tree_entries.is_a?(Array)

    config_entries = tree_entries.select { |entry| entry.is_a?(Hash) && entry["path"] == CONFIG_PATH }
    return false unless config_entries.length == 1
    return false unless config_entries.first["mode"] == "100644" &&
                        config_entries.first["type"] == "blob" && config_entries.first["sha"] == blob_sha

    blob_response = api.request("GET", "#{API_ROOT}/git/blobs/#{blob_sha}")
    blob = json_body!(blob_response)
    return false unless blob["encoding"] == "base64" && blob["content"].is_a?(String)

    content = Base64.strict_decode64(blob["content"].delete("\n"))
    content_sha = Digest::SHA256.hexdigest(content)
    url = pull["html_url"]
    secure_equal?(content_sha, approved_digest) &&
      url.is_a?(String) && url.match?(%r{\Ahttps://github\.com/#{ORG}/#{REPOSITORY}/pull/[1-9][0-9]*\z})
  rescue Error
    raise
  rescue StandardError
    false
  end
  private_class_method :exact_open_baseline_pull?

  def self.publish!(org_read_api, repository_read_api, write_api, actors, approved_digest, expected_main_sha, config_bytes)
    validate_generated_config!(config_bytes, approved_digest)
    authorize_actors!(org_read_api, actors)

    initial_state = preflight!(repository_read_api, approved_digest)
    if initial_state["state"] == "already_open"
      return { "state" => "already_open", "pull_request_url" => initial_state["pull_request_url"] }
    end
    unless initial_state["state"] == "generate" && initial_state["main_sha"] == expected_main_sha
      raise Error, "main or bootstrap state changed after generation; no repository write was made."
    end

    main_commit = json_body!(repository_read_api.request("GET", "#{API_ROOT}/commits/#{expected_main_sha}"))
    main_tree_sha = main_commit.dig("commit", "tree", "sha")
    unless main_tree_sha.is_a?(String) && main_tree_sha.match?(/\A[0-9a-f]{40,64}\z/)
      raise Error, "The current main tree could not be verified; no repository write was made."
    end

    current_main = json_body!(repository_read_api.request("GET", "#{API_ROOT}/git/ref/heads/main"))
    unless current_main.dig("object", "sha") == expected_main_sha
      raise Error, "main changed during publication preflight; no repository write was made."
    end
    current_baseline = repository_read_api.request("GET", "#{API_ROOT}/contents/#{CONFIG_PATH}?ref=main")
    unless current_baseline && current_baseline.status == 404
      raise Error, "The baseline path changed during publication preflight; no repository write was made."
    end

    # Membership is rechecked after the final read-only preflight and directly before the first write.
    authorize_actors!(org_read_api, actors)

    blob = create_object!(write_api, "#{API_ROOT}/git/blobs", {
      "content" => config_bytes.dup.force_encoding(Encoding::UTF_8),
      "encoding" => "utf-8"
    })
    tree = create_object!(write_api, "#{API_ROOT}/git/trees", {
      "base_tree" => main_tree_sha,
      "tree" => [{ "path" => CONFIG_PATH, "mode" => "100644", "type" => "blob", "sha" => blob["sha"] }]
    })
    commit = create_object!(write_api, "#{API_ROOT}/git/commits", {
      "message" => "feat(org): propose initial organization baseline",
      "tree" => tree["sha"],
      "parents" => [expected_main_sha]
    })
    unless commit["sha"].is_a?(String) && commit["sha"].match?(/\A[0-9a-f]{40,64}\z/)
      raise Error, "The bootstrap commit could not be verified; maintainer triage is required."
    end

    create_object!(write_api, "#{API_ROOT}/git/refs", {
      "ref" => "refs/heads/#{BRANCH}",
      "sha" => commit["sha"]
    })

    final_state = preflight!(repository_read_api, approved_digest, allow_branch_sha: commit["sha"])
    if final_state["state"] == "already_open"
      return { "state" => "already_open", "pull_request_url" => final_state["pull_request_url"] }
    end
    unless final_state["state"] == "generate" && final_state["main_sha"] == expected_main_sha
      raise Error, "main or bootstrap state changed during publication; the branch was left for maintainer triage."
    end

    pull = create_object!(write_api, "#{API_ROOT}/pulls", {
      "title" => "feat(org): propose initial orang-gaboets organization baseline",
      "head" => BRANCH,
      "base" => "main",
      "body" => pull_request_body
    })
    number = pull["number"]
    url = pull["html_url"]
    unless number.is_a?(Integer) && number.positive? && url == "https://github.com/#{ORG}/#{REPOSITORY}/pull/#{number}" &&
           pull.dig("head", "sha") == commit["sha"]
      raise Error, "The bootstrap pull request response could not be verified; the branch requires maintainer triage."
    end

    files = list_pull_files(repository_read_api, number)
    unless exact_open_baseline_pull?(repository_read_api, pull, files, expected_main_sha, approved_digest)
      raise Error, "The created pull request does not match the reviewed baseline; it and its branch were left for maintainer triage."
    end
    verify_exact_open_pull_current!(repository_read_api, pull, expected_main_sha)

    { "state" => "created", "pull_request_url" => url }
  rescue Error
    raise
  rescue StandardError
    raise Error, "Publication stopped safely; check the bootstrap branch and request maintainer triage."
  end

  def self.create_object!(api, path, body)
    response = api.request("POST", path, body)
    unless response && response.status == 201 && response.body.is_a?(Hash)
      raise Error, "A control-repository write failed; no retry or overwrite was attempted."
    end

    response.body
  end
  private_class_method :create_object!

  def self.octostate_version
    ENV.fetch("OCTOSTATE_VERSION", "1.3.0")
  end
  private_class_method :octostate_version

  def self.pull_request_body
    <<~BODY
      ## Summary

      Proposes the initial desired-state baseline generated by Octostate v#{octostate_version} from a read-only organization inventory. This workflow does not merge or apply the proposal.

      ## Included coverage

      The configuration models organization members, repositories, teams, team memberships, and team repository permissions. Bootstrap proceeds only when every repository is public and every team is closed (visible to organization members). The `octostate-control-maintainers` team is included.

      Pending invitations are omitted by Octostate by default. Resources or fields outside this Octostate release's configuration coverage are not represented. A failed or incomplete inventory stops before publication.

      This repository is public. The generated configuration passed a private exact-byte SHA-256 review gate before this pull request was opened. Review the proposal and require the Issue #2 validation and read-only preflight checks before merging.
    BODY
  end
  private_class_method :pull_request_body

  def self.write_output(name, value)
    return unless ENV["GITHUB_OUTPUT"] && !ENV["GITHUB_OUTPUT"].empty?
    raise Error, "A workflow output could not be written safely." unless name.match?(/\A[a-z_]+\z/) && value.is_a?(String) && !value.match?(/[\r\n]/)

    File.open(ENV["GITHUB_OUTPUT"], "a") { |file| file.write("#{name}=#{value}\n") }
  rescue Error
    raise
  rescue StandardError
    raise Error, "A workflow output could not be written safely."
  end
  private_class_method :write_output

  def self.api_from_env(name)
    GitHubAPI.new(ENV[name])
  end
  private_class_method :api_from_env

  def self.main(argv = ARGV)
    command = argv.shift
    case command
    when "gate"
      gate!
    when "verify-main"
      verify_trusted_main!(api_from_env("GITHUB_TOKEN"), ENV["GITHUB_SHA"])
    when "authorize"
      authorize_actors!(api_from_env("OCTOSTATE_GITHUB_TOKEN"), ENV["BOOTSTRAP_ACTORS"])
    when "preflight"
      result = preflight!(api_from_env("GITHUB_TOKEN"), ENV["BOOTSTRAP_APPROVED_SHA256"])
      write_output("state", result["state"])
      write_output("main_sha", result["main_sha"]) if result["main_sha"]
      write_output("pull_request_url", result["pull_request_url"]) if result["pull_request_url"]
      puts(result["state"] == "already_open" ? "The exact reviewed bootstrap pull request already exists; no change was made." : "Bootstrap preflight passed.")
    when "recheck"
      result = recheck!(api_from_env("GITHUB_TOKEN"), ENV["BOOTSTRAP_APPROVED_SHA256"], ENV["BOOTSTRAP_EXPECTED_MAIN_SHA"])
      write_output("state", result["state"])
      write_output("main_sha", result["main_sha"]) if result["main_sha"]
      write_output("pull_request_url", result["pull_request_url"]) if result["pull_request_url"]
      puts(result["state"] == "already_open" ? "The exact reviewed bootstrap pull request already exists; no change was made." : "Bootstrap state is unchanged.")
    when "prepare"
      prepare!(ENV["OCTOSTATE_BIN"], File.join(ENV.fetch("RUNNER_TEMP", "/tmp"), "octostate-bootstrap"),
               ENV["OCTOSTATE_GITHUB_TOKEN"], ENV["BOOTSTRAP_APPROVED_SHA256"])
      puts("Generation, exact-byte review, public-state policy, and offline validation passed.")
    when "publish"
      config_path = File.join(ENV.fetch("RUNNER_TEMP", "/tmp"), "octostate-bootstrap", "config", "organization.yaml")
      result = publish!(api_from_env("OCTOSTATE_GITHUB_TOKEN"), api_from_env("GITHUB_TOKEN"),
                        api_from_env("BOOTSTRAP_WRITER_TOKEN"), ENV["BOOTSTRAP_ACTORS"], ENV["BOOTSTRAP_APPROVED_SHA256"],
                        ENV["BOOTSTRAP_EXPECTED_MAIN_SHA"], File.binread(config_path))
      write_output("state", result["state"])
      write_output("pull_request_url", result["pull_request_url"])
      puts(result["state"] == "created" ? "Bootstrap pull request opened: #{result['pull_request_url']}" : "The exact reviewed bootstrap pull request already exists; no change was made.")
    else
      raise Error, "Unknown bootstrap operation; no action was taken."
    end
    0
  rescue Error => error
    warn("Bootstrap stopped: #{error.message}")
    1
  rescue StandardError
    warn("Bootstrap stopped: an unexpected local error occurred.")
    1
  end
end

if $PROGRAM_NAME == __FILE__
  exit BootstrapOrganization.main
end
